package etatest_test

import (
	"bytes"
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/i-ebraheem/go-eta"
	"github.com/i-ebraheem/go-eta/etatest"
	"github.com/i-ebraheem/go-eta/invoice"
	"github.com/i-ebraheem/go-eta/queue"
	"github.com/i-ebraheem/go-eta/receipt"
)

type store struct {
	rows []*queue.Item
	errs map[string][]eta.FieldError
}

func (s *store) row(id string) *queue.Item {
	n, _ := strconv.Atoi(id)
	return s.rows[n]
}

func (s *store) list(limit int, ok func(queue.Status) bool) (out []queue.Item) {
	for _, r := range s.rows {
		if ok(r.Status) && len(out) < limit {
			out = append(out, *r)
		}
	}
	return out
}

func (s *store) Due(_ context.Context, n int) ([]queue.Item, error) {
	return s.list(n, func(x queue.Status) bool { return x == queue.Pending }), nil
}

func (s *store) ToPoll(_ context.Context, n int) ([]queue.Item, error) {
	return s.list(n, func(x queue.Status) bool { return x == queue.Submitted || x == queue.Valid }), nil
}

func (s *store) Save(_ context.Context, id string, u queue.Update) error {
	r := s.row(id)
	r.Status, r.Attempts, r.NextAttempt = u.Status, u.Attempts, u.NextAttempt
	s.errs[id] = u.Errors
	if len(u.Body) > 0 {
		r.Body = bytes.Clone(u.Body)
	}
	if u.UUID != "" {
		r.UUID = u.UUID
	}
	if u.SubmissionUUID != "" {
		r.SubmissionUUID = u.SubmissionUUID
	}
	return nil
}

// kind is one document kind to run the scenarios over.
type kind struct {
	name      string
	ordered   bool
	transport func(*eta.Client) queue.Transport
	// bodies makes three documents numbered N0, N1 and N2.
	bodies func(*testing.T) [][]byte
	// after is the status a validation or receiver refusal gives.
	after queue.Status
}

var address = invoice.PartyAddress{BranchID: "0", Country: "EG", Governate: "Cairo", RegionCity: "Nasr City",
	Street: "Street", BuildingNumber: "1"}

func invoices(t *testing.T) (out [][]byte) {
	party := invoice.Party{Type: "B", ID: "113317713", Name: "Issuer", Address: address}
	for i := range 3 {
		// Version 0.9 needs no signature.
		doc, err := invoice.Build(invoice.Input{Type: invoice.TypeInvoice, Version: invoice.Version09,
			IssuedAt: time.Now().Add(-time.Hour), ActivityCode: "4772", InternalID: "N" + strconv.Itoa(i),
			Issuer: party, Receiver: invoice.Party{Type: "P"},
			Lines: []invoice.LineInput{{Description: "d", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
				Quantity: eta.AmountFromInt(1), UnitPrice: eta.AmountFromInt(10), NoTax: true}}})
		if err != nil {
			t.Fatal(err)
		}
		body, err := doc.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, body)
	}
	return out
}

// receipts makes a sale, its return and a return without reference, chained.
func receipts(t *testing.T) (out [][]byte) {
	previous, sale := "", ""
	for i, k := range []receipt.Kind{receipt.Sale, receipt.Return, receipt.ReturnWithoutReference} {
		in := receipt.Input{Kind: k, Number: "N" + strconv.Itoa(i), IssuedAt: time.Now().Add(-time.Hour), PreviousUUID: previous,
			Seller: receipt.Seller{RIN: "123456789", CompanyTradeName: "Shop", BranchCode: "0", DeviceSerialNumber: "POS1",
				ActivityCode: "4772", BranchAddress: receipt.Address{Country: "EG", Governate: "Cairo", RegionCity: "Nasr City",
					Street: "Street", BuildingNumber: "1"}},
			Lines: []receipt.Line{{InternalCode: "P1", Description: "d & <e>", ItemType: "EGS", ItemCode: "c", UnitType: "EA",
				Quantity: eta.AmountFromInt(1), UnitPrice: eta.MustAmount("11.4"), TaxInclusive: true,
				Taxes: []receipt.Tax{{Type: "T1", SubType: "V009", Rate: eta.AmountFromInt(14)}}}}}
		switch k {
		case receipt.Sale:
			// An insured sale: the fake recomputes its uuid too.
			in.Contractor = &receipt.ContractorShare{Name: "Insurer", Amount: eta.MustAmount("9")}
		case receipt.Return:
			in.ReferenceUUID = sale
		case receipt.ReturnWithoutReference:
			in.DocumentUseReason, in.SalesIssuedAt = "I", in.IssuedAt.Add(-time.Hour)
		}
		built, err := receipt.Build(in)
		if err != nil {
			t.Fatal(err)
		}
		previous = built.UUID
		if k == receipt.Sale {
			sale = built.UUID
		}
		out = append(out, built.Body)
	}
	return out
}

type harness struct {
	t      *testing.T
	srv    *etatest.Server
	store  *store
	runner *queue.Runner
	clock  time.Time
}

func (h *harness) run() queue.Report {
	h.t.Helper()
	h.clock = h.clock.Add(2 * time.Hour)
	report, err := h.runner.RunOnce(context.Background())
	if err != nil {
		h.t.Fatal(err)
	}
	return report
}

func (h *harness) expect(statuses ...queue.Status) {
	h.t.Helper()
	var got []queue.Status
	for _, r := range h.store.rows {
		got = append(got, r.Status)
	}
	if !slices.Equal(got, statuses) {
		h.t.Fatalf("statuses %v, want %v (%v)", got, statuses, h.store.errs)
	}
}

// sent counts how many times a document was in a submission.
func (h *harness) sent(body []byte) (n int) {
	for _, b := range h.srv.Bodies {
		n += bytes.Count(b, body)
	}
	return n
}

func TestEndToEnd(t *testing.T) {
	const (
		p = queue.Pending
		s = queue.Submitted
		v = queue.Valid
		x = queue.Invalid
	)
	kinds := []kind{
		{"invoice", false, func(c *eta.Client) queue.Transport { return invoice.Transport{Client: c} }, invoices, queue.Rejected},
		{"receipt", true, func(c *eta.Client) queue.Transport { return receipt.Transport{Client: c} }, receipts, queue.Invalid},
	}
	scenarios := map[string]func(*harness, kind){
		"normal": func(h *harness, _ kind) {
			h.run()
			h.expect(s, s, s)
			h.run()
			h.expect(v, v, v)
		},
		"lost response": func(h *harness, _ kind) {
			h.srv.LoseResponse = true
			h.run()
			h.expect(p, p, p)
			h.run()
			h.expect(v, v, v)
		},
		// The lookup runs before ETA has indexed the documents: the same
		// bytes go out again and are answered 422.
		"duplicate": func(h *harness, _ kind) {
			h.srv.LoseResponse, h.srv.Unindexed = true, true
			h.run()
			report := h.run()
			h.expect(p, p, p)
			if len(report.Failures) != 1 || h.store.errs["0"][0].Code != queue.CodeDuplicate {
				h.t.Fatalf("%v %v", report.Failures, h.store.errs)
			}
			h.srv.Unindexed = false
			h.run()
			h.expect(v, v, v)
		},
		"one bad document": func(h *harness, _ kind) {
			h.srv.Reject["N1"] = "bad"
			h.run()
			h.expect(s, x, s)
			if e := h.store.errs["1"]; len(e) != 1 || e[0].Code != "CF001" {
				h.t.Fatalf("%v", e)
			}
			h.run()
			h.expect(v, x, v)
		},
		"outage": func(h *harness, _ kind) {
			h.srv.Down = true
			for range 3 {
				h.run()
				h.expect(p, p, p)
			}
			h.srv.Down = false
			h.run()
			h.run()
			h.expect(v, v, v)
		},
		"refused after acceptance": func(h *harness, k kind) {
			h.run()
			h.expect(s, s, s)
			h.srv.Status[h.store.rows[1].UUID] = string(k.after[0]-'a'+'A') + string(k.after[1:])
			h.run()
			h.expect(v, k.after, v)
			e := h.store.errs["1"]
			if k.name == "receipt" && (len(e) != 1 || e[0].Code != "4043" || e[0].Message == "" || e[0].MessageAr == "" ||
				!strings.HasPrefix(e[0].Field, "itemData[0]")) {
				h.t.Fatalf("%+v", e)
			}
		},
	}
	for _, k := range kinds {
		for name, scenario := range scenarios {
			t.Run(k.name+"/"+name, func(t *testing.T) {
				pos := &eta.POSCredentials{Serial: "POS1", OSVersion: "os", ModelFramework: "1", PreSharedKey: "key"}
				srv, ep := etatest.New(etatest.Options{TB: t, ClientID: "cid", ClientSecret: "secret", POS: pos})
				c, err := eta.New(eta.Options{Endpoints: ep, ClientID: "cid", ClientSecret: "secret", POS: pos,
					MinInterval: -1, SearchInterval: -1})
				if err != nil {
					t.Fatal(err)
				}
				bodies := k.bodies(t)
				h := &harness{t: t, srv: srv, store: &store{errs: map[string][]eta.FieldError{}}, clock: time.Now()}
				for i, b := range bodies {
					h.store.rows = append(h.store.rows, &queue.Item{ID: strconv.Itoa(i), Status: queue.Pending, Body: b})
				}
				h.runner = &queue.Runner{Store: h.store, Transport: k.transport(c), Ordered: k.ordered,
					StatusInterval: -1, Now: func() time.Time { return h.clock }}
				scenario(h, k)
				// Stored bytes are sent unchanged, and only an unconfirmed
				// send is ever repeated.
				for i, b := range bodies {
					if !bytes.Equal(h.store.rows[i].Body, b) || h.sent(b) != 1 {
						t.Errorf("document %d sent %d times", i, h.sent(b))
					}
				}
				if len(srv.SignatureErrors) != 0 {
					t.Error(srv.SignatureErrors)
				}
			})
		}
	}
}
