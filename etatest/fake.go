// Package etatest provides an in-process fake of the ETA identity service and
// e-invoicing and e-receipt APIs for tests. It checks what a real server would
// reject early: the client credentials, the bearer token, every submitted
// invoice's CAdES-BES signature against its ETA serialization and every
// receipt's uuid. It is a model of the SDK, not of the real ETA's behaviour.
package etatest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/cades"
)

// Options configures a fake server.
type Options struct {
	// TB, usually a *testing.T, closes the server when the test ends. Without
	// it the caller must Close.
	TB           interface{ Cleanup(func()) }
	ClientID     string
	ClientSecret string
	// POS, when set, expects point-of-sale authentication.
	POS *eta.POSCredentials
	// TokenTTL is expires_in in seconds (default 3600).
	TokenTTL int
}

// Server is a fake ETA. Lock Mu before reading or changing its fields while
// requests may be in flight.
type Server struct {
	*httptest.Server
	Mu          sync.Mutex
	TokenCalls  int
	Submissions [][]map[string]any // documents per submission
	Bodies      [][]byte           // raw submission request bodies
	// Status per UUID returned for invoices and receipts (default "Valid").
	Status map[string]string
	// Reject makes submissions of these internal IDs or receipt numbers fail
	// per document.
	Reject map[string]string
	// FailNext makes the next API call return this HTTP status (with Retry-After: 1).
	FailNext int
	// Down makes every API call answer 503 until cleared.
	Down bool
	// Unindexed hides accepted documents from search and receipt queries, as
	// an indexing delay would.
	Unindexed bool
	// LoseResponse makes the next submission be processed and then dropped
	// without an answer.
	LoseResponse bool
	// CancelCode, when set, makes cancel requests fail with that error code.
	CancelCode string
	Cancelled  map[string]string // uuid -> reason
	Declined   map[string]string // uuid -> "cancelation" or "rejection"
	// SignatureErrors collects verification failures of submitted documents.
	SignatureErrors []string

	opts       Options
	token      string
	issued     int
	docs       []map[string]any // accepted documents, as listed by /recent
	byInternal map[string]string
	seq        int
	receipts   []*receipt        // accepted receipts, oldest first
	seen       map[[32]byte]bool // submission bodies, for duplicate detection
	receiptSub int
}

// New starts a fake server and returns it with the endpoints to give a client.
func New(o Options) (*Server, eta.Endpoints) {
	if o.TokenTTL == 0 {
		o.TokenTTL = 3600
	}
	s := &Server{opts: o, Status: map[string]string{}, Reject: map[string]string{},
		Cancelled: map[string]string{}, byInternal: map[string]string{},
		Declined: map[string]string{}, seen: map[[32]byte]bool{}}
	s.Server = httptest.NewServer(http.HandlerFunc(s.handle))
	if o.TB != nil {
		o.TB.Cleanup(s.Close)
	}
	return s, eta.Endpoints{Identity: s.URL, API: s.URL, Portal: s.URL}
}

// RevokeTokens makes the tokens issued so far answer 401.
func (s *Server) RevokeTokens() {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	s.token = ""
}

// ForgetSubmissions ends the window in which an identical submission is
// answered 422.
func (s *Server) ForgetSubmissions() {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	clear(s.seen)
}

// duplicate answers 422 to a body seen before. The caller holds Mu.
func (s *Server) duplicate(w http.ResponseWriter, body []byte) bool {
	sum := sha256.Sum256(body)
	if !s.seen[sum] {
		s.seen[sum] = true
		return false
	}
	w.Header().Set("Retry-After", "600")
	writeJSON(w, 422, etaErr("DuplicateSubmission", "identical submission"))
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func etaErr(code, msg string) map[string]any {
	return map[string]any{"error": map[string]any{"code": code, "message": msg, "target": "", "details": []any{}}}
}

func (s *Server) authorised(r *http.Request) bool {
	_ = r.ParseForm()
	if r.PostForm.Get("grant_type") != "client_credentials" {
		return false
	}
	if p := s.opts.POS; p != nil {
		return r.PostForm.Get("client_id") == s.opts.ClientID && r.PostForm.Get("client_secret") == s.opts.ClientSecret &&
			r.Header.Get("posserial") == p.Serial && r.Header.Get("pososversion") == p.OSVersion &&
			r.Header.Get("posmodelframework") == p.ModelFramework && r.Header.Get("presharedkey") == p.PreSharedKey
	}
	id, sec, ok := r.BasicAuth()
	return ok && id == s.opts.ClientID && sec == s.opts.ClientSecret
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request) {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	if r.URL.Path == "/connect/token" {
		s.TokenCalls++
		if !s.authorised(r) {
			writeJSON(w, 400, map[string]string{"error": "invalid_client"})
			return
		}
		s.issued++
		s.token = fmt.Sprintf("fake-access-token-%d", s.issued)
		writeJSON(w, 200, map[string]any{"access_token": s.token, "expires_in": s.opts.TokenTTL, "token_type": "Bearer", "scope": "InvoicingAPI"})
		return
	}
	if s.token == "" || r.Header.Get("Authorization") != "Bearer "+s.token {
		w.WriteHeader(401)
		return
	}
	if s.FailNext != 0 {
		st := s.FailNext
		s.FailNext = 0
		w.Header().Set("Retry-After", "1")
		writeJSON(w, st, etaErr("TooManyRequests", "slow down"))
		return
	}
	if s.Down {
		writeJSON(w, 503, etaErr("Unavailable", "down"))
		return
	}
	switch {
	case s.handleReceipts(w, r):
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1.0/documents/search":
		s.search(w, r)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/raw"):
		uuid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1.0/documents/"), "/raw")
		writeJSON(w, 200, map[string]any{"uuid": uuid, "status": s.statusOf(uuid)})
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pdf"):
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = io.WriteString(w, "%PDF-1.4 fake")
	case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/decline/"):
		uuid, action, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v1.0/documents/state/"), "/decline/")
		if action != "cancelation" && action != "rejection" {
			writeJSON(w, 404, etaErr("NotFound", r.URL.Path))
			return
		}
		s.Declined[uuid] = action
	case r.Method == http.MethodPost && strings.EqualFold(r.URL.Path, "/api/v1/documentsubmissions"):
		s.submit(w, r)
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1.0/documents/recent":
		s.recent(w, r)
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/details"):
		uuid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1.0/documents/"), "/details")
		st := s.statusOf(uuid)
		out := map[string]any{"uuid": uuid, "status": st, "longId": "LONG" + uuid}
		if st == "Invalid" {
			out["validationResults"] = map[string]any{"status": "Invalid", "validationSteps": []any{
				map[string]any{"name": "Core fields validator", "status": "Invalid",
					"error": map[string]any{"code": "CF310", "message": "Invalid tax type", "target": "taxType", "details": []any{}}},
			}}
		}
		writeJSON(w, 200, out)
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v1.0/documents/state/"):
		uuid := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/v1.0/documents/state/"), "/state")
		var in struct{ Status, Reason string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		if s.CancelCode != "" {
			writeJSON(w, 400, etaErr(s.CancelCode, "cannot cancel"))
			return
		}
		if in.Status != "cancelled" || in.Reason == "" {
			writeJSON(w, 400, etaErr("BadRequest", "bad state change"))
			return
		}
		s.Cancelled[uuid] = in.Reason
		s.Status[uuid] = "Cancelled"
		w.WriteHeader(200)
	default:
		writeJSON(w, 404, etaErr("NotFound", r.URL.Path))
	}
}

func (s *Server) statusOf(uuid string) string {
	if st := s.Status[uuid]; st != "" {
		return st
	}
	return "Valid"
}

func (s *Server) recent(w http.ResponseWriter, r *http.Request) {
	page, _ := strconv.Atoi(r.URL.Query().Get("pageNo"))
	size, _ := strconv.Atoi(r.URL.Query().Get("pageSize"))
	page, size = max(page, 1), max(size, 1)
	out := []any{}
	for i := (page - 1) * size; i < len(s.docs) && i < page*size; i++ {
		d := map[string]any{}
		for k, v := range s.docs[len(s.docs)-1-i] { // newest first
			d[k] = v
		}
		d["status"] = s.statusOf(d["uuid"].(string))
		out = append(out, d)
	}
	writeJSON(w, 200, map[string]any{"result": out})
}

// search models the document search: a date range is mandatory and results are
// paged by a continuation token.
func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	from, err1 := time.Parse("2006-01-02T15:04:05", strings.TrimSuffix(q.Get("issueDateFrom"), "Z"))
	to, err2 := time.Parse("2006-01-02T15:04:05", strings.TrimSuffix(q.Get("issueDateTo"), "Z"))
	if err1 != nil || err2 != nil || to.Before(from) || to.Sub(from) > 30*24*time.Hour {
		writeJSON(w, 400, etaErr("BadArgument", "an issue date range of at most 30 days is required"))
		return
	}
	found := []any{}
	for i := len(s.docs) - 1; i >= 0 && !s.Unindexed; i-- {
		doc := s.docs[i]
		at, err := time.Parse(time.RFC3339, doc["dateTimeIssued"].(string))
		if id := q.Get("internalID"); id != "" && doc["internalId"] != id || err == nil && (at.Before(from) || at.After(to)) {
			continue
		}
		d := maps.Clone(doc)
		d["status"] = s.statusOf(d["uuid"].(string))
		found = append(found, d)
	}
	start, _ := strconv.Atoi(q.Get("continuationToken"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if size <= 0 {
		size = 10
	}
	start = min(max(start, 0), len(found))
	end := min(start+size, len(found))
	token := "EndofResultSet"
	if end < len(found) {
		token = strconv.Itoa(end)
	}
	writeJSON(w, 200, map[string]any{"result": found[start:end], "metadata": map[string]any{"continuationToken": token}})
}

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var body struct {
		Documents []json.RawMessage `json:"documents"`
	}
	if err != nil || json.Unmarshal(raw, &body) != nil || len(body.Documents) == 0 {
		writeJSON(w, 400, etaErr("BadStructure", "bad submission"))
		return
	}
	if s.duplicate(w, raw) {
		return
	}
	s.Bodies = append(s.Bodies, raw)
	var docs []map[string]any
	accepted, rejected := []any{}, []any{}
	sub := fmt.Sprintf("SUB%023d", len(s.Submissions)+1)
	for _, raw := range body.Documents {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		docs = append(docs, m)
		iid, _ := m["internalID"].(string)
		if msg, ok := s.Reject[iid]; ok {
			rejected = append(rejected, map[string]any{"internalId": iid, "error": map[string]any{"code": "Rejected", "message": msg,
				"target": iid, "details": []any{map[string]any{"code": "CF001", "message": msg, "target": "receiver.id"}}}})
			continue
		}
		if err := s.verify(raw, m); err != nil {
			s.SignatureErrors = append(s.SignatureErrors, iid+": "+err.Error())
			rejected = append(rejected, map[string]any{"internalId": iid, "error": map[string]any{"code": "SignatureInvalid", "message": err.Error()}})
			continue
		}
		s.seq++
		uuid := fmt.Sprintf("FAKEUUID%018d", s.seq)
		s.byInternal[iid] = uuid
		issuer, _ := m["issuer"].(map[string]any)
		issuerID, _ := issuer["id"].(string)
		issued, _ := m["dateTimeIssued"].(string)
		s.docs = append(s.docs, map[string]any{"uuid": uuid, "longId": "LONG" + uuid, "internalId": iid,
			"submissionUUID": sub, "dateTimeIssued": issued, "issuerId": issuerID})
		accepted = append(accepted, map[string]any{"uuid": uuid, "longId": "LONG" + uuid, "internalId": iid})
	}
	s.Submissions = append(s.Submissions, docs)
	if s.LoseResponse {
		s.LoseResponse = false
		panic(http.ErrAbortHandler) // closes the connection
	}
	writeJSON(w, 202, map[string]any{"submissionUUID": sub, "acceptedDocuments": accepted, "rejectedDocuments": rejected})
}

func (s *Server) verify(raw json.RawMessage, m map[string]any) error {
	if m["documentTypeVersion"] == "0.9" {
		return nil
	}
	sigs, _ := m["signatures"].([]any)
	if len(sigs) != 1 {
		return fmt.Errorf("expected one signature, got %d", len(sigs))
	}
	sig, _ := sigs[0].(map[string]any)
	if sig["signatureType"] != "I" {
		return fmt.Errorf("signatureType %v", sig["signatureType"])
	}
	der, err := base64.StdEncoding.DecodeString(fmt.Sprint(sig["value"]))
	if err != nil {
		return err
	}
	canonical, err := eta.Serialize(raw)
	if err != nil {
		return err
	}
	_, err = cades.Verify(der, []byte(canonical))
	return err
}

// UUIDFor returns the UUID assigned to an internal ID.
func (s *Server) UUIDFor(internalID string) string {
	s.Mu.Lock()
	defer s.Mu.Unlock()
	return s.byInternal[internalID]
}
