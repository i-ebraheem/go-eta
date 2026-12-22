package etatest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/i-ebraheem/go-eta"
)

type receipt struct {
	uuid, number, submission, issued string
	total                            json.Number
	raw                              json.RawMessage
}

// handleReceipts serves the e-receipt paths and reports whether it did. The
// caller holds Mu.
func (s *Server) handleReceipts(w http.ResponseWriter, r *http.Request) bool {
	path := r.URL.Path
	if s.Unindexed && r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v1/receipts/") {
		writeJSON(w, 404, etaErr("NotFound", "not indexed yet"))
		return true
	}
	switch {
	case r.Method == http.MethodPost && path == "/api/v1/receiptsubmissions":
		s.submitReceipts(w, r)
	case r.Method == http.MethodGet && (path == "/api/v1/receipts/search" || path == "/api/v1/receipts/recent"):
		s.listReceipts(w, r, s.receipts, false)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v1/receiptsubmissions/"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/api/v1/receiptsubmissions/"), "/details")
		var in []*receipt
		for _, rc := range s.receipts {
			if rc.submission == id {
				in = append(in, rc)
			}
		}
		if in == nil {
			writeJSON(w, 404, etaErr("NotFound", "no such submission"))
			return true
		}
		s.listReceipts(w, r, in, true)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/v1/receipts/"):
		uuid, what, _ := strings.Cut(strings.TrimPrefix(path, "/api/v1/receipts/"), "/")
		rc := s.receipt(uuid)
		switch {
		case rc == nil:
			writeJSON(w, 404, etaErr("NotFound", "no such receipt"))
		case what == "details":
			writeJSON(w, 200, map[string]any{"submissionUUID": rc.submission, "receipt": s.summary(rc)})
		case what == "raw":
			writeJSON(w, 200, map[string]any{"submissionUUID": rc.submission, "receipt": rc.raw})
		default:
			writeJSON(w, 404, etaErr("NotFound", path))
		}
	default:
		return false
	}
	return true
}

func (s *Server) receipt(uuid string) *receipt {
	for _, rc := range s.receipts {
		if strings.EqualFold(rc.uuid, uuid) {
			return rc
		}
	}
	return nil
}

func (s *Server) summary(rc *receipt) map[string]any {
	return map[string]any{"uuid": rc.uuid, "longId": "LONG" + rc.uuid, "receiptNumber": rc.number,
		"submissionUuid": rc.submission, "dateTimeIssued": rc.issued, "totalAmount": rc.total,
		"status": s.statusOf(rc.uuid)}
}

func (s *Server) listReceipts(w http.ResponseWriter, r *http.Request, all []*receipt, withErrors bool) {
	q := r.URL.Query()
	match := []any{}
	invalid := 0
	for _, rc := range all {
		if v := q.Get("Uuid"); v != "" && !strings.EqualFold(v, rc.uuid) {
			continue
		}
		if v := q.Get("ReceiptNumber"); v != "" && v != rc.number {
			continue
		}
		m := s.summary(rc)
		if s.statusOf(rc.uuid) == "Invalid" {
			invalid++
			if withErrors {
				m["errors"] = []any{map[string]any{"stepName": "Core fields validator", "stepNameAr": "التحقق من الحقول",
					"error": map[string]any{"propertyPath": "itemData[0].taxableItems", "errorCode": "4043",
						"error": "Invalid tax", "errorAr": "ضريبة غير صحيحة", "innerError": nil}}}
			}
		}
		match = append(match, m)
	}
	page, _ := strconv.Atoi(q.Get("PageNo"))
	size, _ := strconv.Atoi(q.Get("PageSize"))
	page = max(page, 1)
	if size <= 0 {
		size = 10
	}
	start := min((page-1)*size, len(match))
	out := map[string]any{"receipts": match[start:min(start+size, len(match))],
		"metadata": map[string]any{"totalPages": (len(match) + size - 1) / size, "totalCount": len(match)}}
	if withErrors {
		status := "Valid"
		if invalid > 0 {
			status = "Invalid"
		}
		out["status"], out["receiptsCount"], out["invalidReceiptCount"] = status, len(all), invalid
	}
	writeJSON(w, 200, out)
}

// receiptUUID recomputes a receipt's uuid from its bytes, as the SDK
// describes: the serialization hashed with the header's uuid empty.
func receiptUUID(raw []byte, claimed string) (string, error) {
	blank := bytes.Replace(raw, []byte(`"uuid":"`+claimed+`"`), []byte(`"uuid":""`), 1)
	text, err := eta.Serialize(blank)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:]), nil
}

func (s *Server) submitReceipts(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	var body struct {
		Receipts []json.RawMessage `json:"receipts"`
	}
	if err != nil || json.Unmarshal(raw, &body) != nil || len(body.Receipts) == 0 {
		writeJSON(w, 400, etaErr("BadStructure", "bad submission"))
		return
	}
	if s.duplicate(w, raw) {
		return
	}
	s.Bodies = append(s.Bodies, raw)
	s.receiptSub++
	sub := fmt.Sprintf("RSUB%022d", s.receiptSub)
	var docs []map[string]any
	accepted, rejected := []any{}, []any{}
	for _, raw := range body.Receipts {
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		docs = append(docs, m)
		var d struct {
			Header struct {
				UUID          string `json:"uuid"`
				ReceiptNumber string `json:"receiptNumber"`
				Issued        string `json:"dateTimeIssued"`
			} `json:"header"`
			TotalAmount json.Number `json:"totalAmount"`
		}
		_ = json.Unmarshal(raw, &d)
		h := d.Header
		refuse := func(code, msg, path string) {
			rejected = append(rejected, map[string]any{"uuid": h.UUID, "receiptNumber": h.ReceiptNumber,
				"error": map[string]any{"code": "ValidationError", "message": "receipt refused", "details": []any{
					map[string]any{"code": code, "message": msg, "propertyPath": path}}}})
		}
		want, err := receiptUUID(raw, h.UUID)
		switch msg, bad := s.Reject[h.ReceiptNumber]; {
		case bad:
			refuse("CF001", msg, "header.receiptNumber")
		case err != nil || !strings.EqualFold(want, h.UUID):
			refuse("InvalidUUID", "the uuid does not match the receipt", "header.uuid")
		case s.receipt(h.UUID) != nil:
			refuse("DuplicateUUID", "already submitted", "header.uuid")
		default:
			s.receipts = append(s.receipts, &receipt{uuid: h.UUID, number: h.ReceiptNumber, submission: sub,
				issued: h.Issued, total: d.TotalAmount, raw: bytes.Clone(raw)})
			accepted = append(accepted, map[string]any{"uuid": h.UUID, "longId": "LONG" + h.UUID, "receiptNumber": h.ReceiptNumber})
		}
	}
	s.Submissions = append(s.Submissions, docs)
	if s.LoseResponse {
		s.LoseResponse = false
		panic(http.ErrAbortHandler)
	}
	writeJSON(w, 202, map[string]any{"submissionUUID": sub, "acceptedDocuments": accepted, "rejectedDocuments": rejected})
}
