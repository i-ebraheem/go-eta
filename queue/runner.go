package queue

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Runner makes one pass at a time. Zero values of the tuning
// fields mean their defaults. Do not change fields during a pass.
type Runner struct {
	Store     Store
	Transport Transport
	// Prepare, when set, builds and signs the body of a row that has none. An
	// eta.FieldErrors result makes the row Invalid; any other error defers it.
	// Configuration problems (issuer details, activity code, signer) concern
	// every row: return them wrapped in Hold, never as eta.FieldErrors. A plain
	// error is retried for every row, which a token with a wrong PIN does not
	// survive.
	Prepare func(context.Context, Item) ([]byte, error)
	// Ordered keeps chain order (receipts): sending stops at the first row not
	// yet due and after any deferral, so nothing overtakes.
	Ordered bool
	// RebuildUnsent gives Prepare a row again although it has a Body, as long as
	// Attempts is zero: no send of it can have reached ETA, so it may be built
	// with a new issue time and new settings. Prepare must then ignore
	// Item.Body. After a Hold the other rows are sent as stored. Only for a
	// store whose every send goes through the runner. It needs Prepare and is
	// refused with Ordered.
	RebuildUnsent bool
	// ClaimFor is how long a claim on a Claimer store lasts, default 10 min.
	// Keep it well above the longest request: once it expires another process
	// may send the row. A claim is left to run out, not released, when a request
	// was made and the row's outcome could not be saved.
	ClaimFor time.Duration
	// Limits overrides the transport's; default 100 documents, 1,500,000 bytes.
	Limits Limits

	DueLimit  int // rows per pass, default 500
	PollLimit int // status requests per pass, default 20

	PollAfter      time.Duration // first and next status poll, default 30 s; negative none
	StatusInterval time.Duration // between status and lookup calls, default 500 ms; negative none
	RetryDelay     time.Duration // rate limit, duplicate, failed lookup or poll; default 60 s
	AuthDelay      time.Duration // refused access or failed Prepare; default 15 min
	Backoff        time.Duration // first network or 5xx delay, doubling; default 1 min
	MaxBackoff     time.Duration // default 1 h

	Now func() time.Time

	mu       sync.Mutex
	lastCall time.Time // latest status or lookup call
}

func (r *Runner) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

func orDefault[T int | time.Duration](v, def T) T {
	if v == 0 {
		return def
	}
	return max(v, 0)
}

func positive[T int | time.Duration](v, def T) T {
	if v <= 0 {
		return def
	}
	return v
}

func (r *Runner) limits() Limits {
	var l Limits
	if t, ok := r.Transport.(Limiter); ok {
		l = t.Limits()
	}
	if r.Limits.Count > 0 {
		l.Count = r.Limits.Count
	}
	if r.Limits.Bytes > 0 {
		l.Bytes = r.Limits.Bytes
	}
	if r.Limits.Envelope > 0 {
		l.Envelope = r.Limits.Envelope
	}
	l.Count = positive(l.Count, 100)
	l.Bytes = positive(l.Bytes, 1_500_000)
	l.Envelope = positive(l.Envelope, 64)
	return l
}

func (r *Runner) backoff(attempts int) time.Duration {
	d, top := positive(r.Backoff, time.Minute), positive(r.MaxBackoff, time.Hour)
	for i := 1; i < attempts && d < top; i++ {
		d *= 2
	}
	return min(d, top)
}

// failure is a classified ETA or network error.
type failure struct {
	code  string
	delay time.Duration // zero: exponential back-off
	kind  eta.ErrorKind // empty when ETA did not answer
	// undelivered: ETA certainly did not take the request, so it does not
	// count as an attempt.
	undelivered bool
}

// holdsAll reports failures that concern every row, not just the ones sent.
func (f failure) holdsAll() bool { return f.code == CodeAuth || f.code == CodeRateLimited }

// rowFault reports answers that may be the fault of one document.
func (f failure) rowFault() bool {
	return f.kind == eta.KindBadRequest || f.kind == eta.KindTooLarge
}

func (r *Runner) classify(err error) failure {
	retry, auth := positive(r.RetryDelay, time.Minute), positive(r.AuthDelay, 15*time.Minute)
	var ae *eta.APIError
	if !errors.As(err, &ae) {
		return failure{code: CodeUnavailable}
	}
	f := failure{kind: ae.Kind()}
	switch f.kind {
	case eta.KindRateLimited:
		f.code, f.delay = CodeRateLimited, positive(ae.RetryAfter, retry)
		f.undelivered = ae.Status == 429 || ae.Token
	case eta.KindDuplicate:
		f.code, f.delay = CodeDuplicate, positive(ae.RetryAfter, retry)
	case eta.KindServer:
		f.code, f.undelivered = CodeUnavailable, ae.Token
	case eta.KindBadRequest, eta.KindTooLarge:
		f.code, f.delay, f.undelivered = CodeRefused, auth, true
	default: // auth and other refusals: a settings problem, never the row's
		f.code, f.delay, f.undelivered = CodeAuth, auth, true
		if ae.Status < 400 || ae.Status >= 500 {
			f.code = CodeUnavailable
		}
	}
	return f
}

func problem(code string, err error) []eta.FieldError {
	return []eta.FieldError{{Code: code, Message: err.Error()}}
}

// pass is the state of one RunOnce, Submit or Refresh.
type pass struct {
	r      *Runner
	ctx    context.Context
	report *Report

	claimer Claimer // nil when the Store is not one
	owner   string  // random, one per pass
	claims  map[string]bool
	claimed []string // IDs in the order they were claimed
	// sending holds the claimed rows handed to Transport.Submit and not saved
	// since: ETA may be taking them, so their claims are not released.
	sending map[string]bool
	direct  bool // Submit: rows are taken whatever their NextAttempt
	lost    bool // a claim was lost after sending
}

func (p *pass) until() time.Time {
	if p.claimer == nil {
		return time.Time{}
	}
	return p.r.now().Add(positive(p.r.ClaimFor, 10*time.Minute))
}

// claim takes a row before working on it and returns it as it is now. Without
// a Claimer every row is the pass's already.
func (p *pass) claim(it Item) (Item, bool, error) {
	if p.claimer == nil {
		return it, true, nil
	}
	if p.claims[it.ID] {
		return it, false, nil
	}
	got, ok, err := p.claimer.Claim(p.ctx, it.ID, p.owner, p.until())
	if err != nil {
		return it, false, fmt.Errorf("claim row %s: %w", it.ID, err)
	}
	if !ok {
		return it, false, nil
	}
	p.claims[it.ID] = true
	p.claimed = append(p.claimed, it.ID)
	got.ID = it.ID
	if got.Status == "" {
		got.Status = Pending
	}
	return got, true, nil
}

// release gives back the claims no Save has ended, even after the context has,
// except those of rows still sending.
func (p *pass) release() error {
	var errs []error
	for _, id := range p.claimed {
		if !p.claims[id] || p.sending[id] {
			continue
		}
		delete(p.claims, id)
		if err := p.claimer.Release(context.WithoutCancel(p.ctx), id, p.owner); err != nil && !errors.Is(err, ErrClaimLost) {
			errs = append(errs, fmt.Errorf("release row %s: %w", id, err))
		}
	}
	p.claimed = nil
	return errors.Join(errs...)
}

func lost(err error) bool { return errors.Is(err, ErrClaimLost) }

// after handles a save that follows a request: a lost claim is reported and the
// other rows are still saved.
func (p *pass) after(err error) error {
	if lost(err) {
		p.lost = true
		p.report.Failures = append(p.report.Failures, err)
		return nil
	}
	return err
}

// save writes u even when the context has just ended, so that an answer
// already received is not lost.
func (p *pass) save(it Item, u Update) error {
	u.At = p.r.now()
	switch {
	case p.claims[it.ID]:
		u.Owner = p.owner
	case p.claimer != nil && it.Status == Pending: // never write a row that is not ours
		return fmt.Errorf("save row %s: %w", it.ID, ErrClaimLost)
	}
	if err := p.r.Store.Save(context.WithoutCancel(p.ctx), it.ID, u); err != nil {
		if lost(err) {
			delete(p.claims, it.ID)
		}
		return fmt.Errorf("save row %s: %w", it.ID, err)
	}
	delete(p.sending, it.ID)
	if u.ClaimUntil.IsZero() {
		delete(p.claims, it.ID)
	}
	if from := it.Status; u.Status != from && from != "" {
		p.report.Changes = append(p.report.Changes, Change{ID: it.ID, From: from, To: u.Status})
	}
	return nil
}

// later defers a row without changing its status.
func (p *pass) later(it Item, attempts int, delay time.Duration, errs []eta.FieldError) error {
	err := p.save(it, Update{Status: it.Status, Attempts: attempts, NextAttempt: p.r.now().Add(delay), Errors: errs})
	if !lost(err) {
		p.report.Deferred++
	}
	return err
}

func (p *pass) invalid(it Item, attempts int, errs []eta.FieldError) error {
	return p.save(it, Update{Status: Invalid, Attempts: attempts, Errors: errs})
}

// pace spaces status and lookup calls.
func (p *pass) pace() error {
	gap := orDefault(p.r.StatusInterval, 500*time.Millisecond)
	if wait := time.Until(p.r.lastCall.Add(gap)); gap > 0 && !p.r.lastCall.IsZero() && wait > 0 {
		t := time.NewTimer(wait)
		defer t.Stop()
		select {
		case <-t.C:
		case <-p.ctx.Done():
		}
	}
	p.r.lastCall = time.Now()
	return p.ctx.Err()
}

// RunOnce sends what is due, then polls. ETA and network failures are recorded
// on the rows and in the Report; the error is for a store failure, an ended
// context, a misconfigured Runner or ErrBusy. A Runner makes one pass at a
// time; only a Claimer store guards against a second Runner or process over the
// same rows.
func (r *Runner) RunOnce(ctx context.Context) (Report, error) {
	var report Report
	p, err := r.begin(ctx, &report)
	if err != nil {
		return report, err
	}
	defer r.mu.Unlock()
	items, err := p.load("due rows", r.Store.Due, positive(r.DueLimit, 500))
	blocked := false
	if err == nil {
		blocked, err = p.send(items)
	}
	if err == nil && !blocked {
		limit := positive(r.PollLimit, 20)
		if items, err = p.load("rows to poll", r.Store.ToPoll, limit); err == nil {
			now := r.now()
			due := items[:0:0]
			for _, it := range items {
				if it.Status != Pending && !it.NextAttempt.After(now) && len(due) < limit {
					due = append(due, it)
				}
			}
			err = p.poll(due)
		}
	}
	if err == nil {
		err = ctx.Err()
	}
	return report, err
}

// Submit is the sending half of a pass for just these rows, whatever their
// NextAttempt. Only the IDs are used: each row is claimed and taken as the
// Store then has it, so a row already sent is not sent again. The Store must
// therefore be a Claimer. Refused with Ordered, where a row must not overtake
// an older one.
func (r *Runner) Submit(ctx context.Context, items ...Item) (Report, error) {
	var report Report
	if r.Ordered {
		return report, errors.New("queue: Submit is not for Ordered runners; use RunOnce")
	}
	p, err := r.begin(ctx, &report)
	if err != nil {
		return report, err
	}
	defer r.mu.Unlock()
	if p.claimer == nil {
		return report, errors.New("queue: Submit needs a Store that is a Claimer, or an outdated Item could be sent twice")
	}
	p.direct = true
	seen := map[string]bool{}
	var rows []Item
	for _, it := range items {
		if !seen[it.ID] {
			seen[it.ID] = true
			rows = append(rows, it)
		}
	}
	_, err = p.send(rows)
	if err == nil {
		err = ctx.Err()
	}
	return report, err
}

// Refresh is the polling half of a pass for just these rows, whatever their
// NextAttempt and PollLimit. Pass them as just loaded from the Store; Pending
// rows are left alone.
func (r *Runner) Refresh(ctx context.Context, items ...Item) (Report, error) {
	var report Report
	p, err := r.begin(ctx, &report)
	if err != nil {
		return report, err
	}
	defer r.mu.Unlock()
	var rows []Item
	for _, it := range items {
		if it.Status != Pending && it.Status != "" {
			rows = append(rows, it)
		}
	}
	err = p.poll(rows)
	if err == nil {
		err = ctx.Err()
	}
	return report, err
}

// begin checks the Runner and takes the pass lock, which the caller releases.
func (r *Runner) begin(ctx context.Context, report *Report) (*pass, error) {
	if r.Store == nil || r.Transport == nil {
		return nil, errors.New("queue: Store and Transport are required")
	}
	if r.RebuildUnsent && (r.Ordered || r.Prepare == nil) {
		return nil, errors.New("queue: RebuildUnsent needs Prepare and is not for Ordered runners")
	}
	if !r.mu.TryLock() {
		return nil, ErrBusy
	}
	p := &pass{r: r, ctx: ctx, report: report}
	if c, ok := r.Store.(Claimer); ok {
		p.claimer, p.owner = c, rand.Text()
		p.claims, p.sending = map[string]bool{}, map[string]bool{}
	}
	return p, nil
}

func (p *pass) load(what string, list func(context.Context, int) ([]Item, error), limit int) ([]Item, error) {
	if err := p.ctx.Err(); err != nil {
		return nil, err
	}
	items, err := list(p.ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("load %s: %w", what, err)
	}
	return items, nil
}

// send submits rows. blocked means ETA refused access or asked to slow down, so
// the pass must not poll either.
func (p *pass) send(items []Item) (blocked bool, err error) {
	r := p.r
	if err := p.ctx.Err(); err != nil {
		return false, err
	}
	defer func() {
		if e := p.release(); e != nil {
			err = errors.Join(err, e)
		}
	}()
	ready, blocked, err := p.collect(items)
	if err != nil || blocked {
		return blocked, err
	}

	limits := r.limits()
	var batches [][]Item
	var batch []Item
	size := limits.Envelope
	for _, it := range ready {
		add := len(it.Body)
		if len(batch) > 0 {
			add++ // comma
		}
		if len(batch) > 0 && (len(batch) >= limits.Count || size+add > limits.Bytes) {
			batches = append(batches, batch)
			batch, size, add = nil, limits.Envelope, len(it.Body)
		}
		batch = append(batch, it)
		size += add
	}
	if len(batch) > 0 {
		batches = append(batches, batch)
	}

	for len(batches) > 0 {
		if err := p.ctx.Err(); err != nil {
			return false, err
		}
		batch, batches = batches[0], batches[1:]
		out, err := p.submit(batch)
		if err != nil {
			return false, err
		}
		switch {
		case out.split:
			singles := make([][]Item, len(out.resend))
			for i := range out.resend {
				singles[i] = out.resend[i : i+1]
			}
			if out.stop {
				batches = singles
			} else {
				batches = append(singles, batches...)
			}
		case out.fail == nil:
			if out.stop || out.deferred && r.Ordered {
				return false, nil
			}
		case out.fail.holdsAll():
			if !r.Ordered { // in Ordered mode the first deferred row blocks the rest
				for _, rest := range batches {
					for _, it := range rest {
						if err := p.later(it, it.Attempts, out.fail.delay, problem(out.fail.code, out.err)); err != nil && !lost(err) {
							return true, err
						}
					}
				}
			}
			return true, nil
		case r.Ordered || out.fail.code == CodeUnavailable:
			return false, nil
		}
	}
	return false, nil
}

// collect claims rows, looks up those that may already have arrived, prepares
// missing bodies and returns the rows to send, in order. In Ordered mode a row
// that cannot be had or saved ends the list.
func (p *pass) collect(items []Item) (ready []Item, blocked bool, err error) {
	r := p.r
	limits := r.limits()
	lookuper, canLookup := r.Transport.(Lookuper)
	now := r.now()
	held := false // Prepare reported a problem of every row
	wanted := func(it Item) bool {
		return (it.Status == "" || it.Status == Pending) && (p.direct || !it.NextAttempt.After(now))
	}
	for i, it := range items {
		if err := p.ctx.Err(); err != nil {
			return nil, false, err
		}
		if !p.direct { // Submit's items are only IDs until claimed
			if it.Status != "" && it.Status != Pending {
				continue
			}
			if !wanted(it) {
				if r.Ordered {
					break
				}
				continue
			}
			if held && len(it.Body) == 0 && it.Attempts == 0 {
				if r.Ordered {
					break
				}
				continue
			}
		}
		it, ok, err := p.claim(it)
		if err != nil {
			return nil, false, err
		}
		if !ok || !wanted(it) {
			if r.Ordered {
				break
			}
			continue
		}
		it.Status = Pending
		if it.Attempts > 0 && canLookup {
			if err := p.pace(); err != nil {
				return nil, false, err
			}
			state, err := lookuper.Lookup(p.ctx, it)
			switch {
			case err == nil:
				if err := p.found(it, state); lost(err) {
					if r.Ordered {
						return ready, false, nil
					}
				} else if err != nil {
					return nil, false, err
				}
				continue
			case errors.Is(err, ErrNotFound): // send it again
			case p.ctx.Err() != nil:
				return nil, false, p.ctx.Err()
			default:
				// A failed lookup says nothing about the document.
				f := r.classify(err)
				if !f.holdsAll() {
					f.code, f.delay = CodeLookupFailed, positive(f.delay, positive(r.RetryDelay, time.Minute))
				}
				p.report.Failures = append(p.report.Failures, err)
				if err2 := p.later(it, it.Attempts, f.delay, problem(f.code, err)); err2 != nil && !lost(err2) {
					return nil, false, err2
				}
				if f.holdsAll() {
					if !r.Ordered {
						for _, rest := range ready {
							if err2 := p.later(rest, rest.Attempts, f.delay, problem(f.code, err)); err2 != nil && !lost(err2) {
								return nil, true, err2
							}
						}
						for _, rest := range items[i+1:] {
							if !wanted(rest) {
								continue
							}
							rest, ok, err2 := p.claim(rest)
							if err2 != nil {
								return nil, true, err2
							}
							if !ok || !wanted(rest) {
								continue
							}
							rest.Status = Pending
							if err2 := p.later(rest, rest.Attempts, f.delay, problem(f.code, err)); err2 != nil && !lost(err2) {
								return nil, true, err2
							}
						}
					}
					return nil, true, nil
				}
				if r.Ordered {
					return ready, false, nil
				}
				continue
			}
		}
		rebuild := r.RebuildUnsent && it.Attempts == 0 && !held
		if len(it.Body) == 0 || rebuild {
			if held {
				if r.Ordered {
					return ready, false, nil
				}
				continue
			}
			body, err := []byte(nil), errors.New("the row has no body and there is no Prepare")
			if r.Prepare != nil {
				body, err = r.Prepare(p.ctx, it)
				if err == nil && len(body) == 0 {
					err = errors.New("prepare returned an empty body")
				}
			}
			var fields eta.FieldErrors
			var hold *holdError
			held = errors.As(err, &hold)
			switch {
			case !held && errors.As(err, &fields):
				if err := p.invalid(it, it.Attempts, fields); lost(err) {
					if r.Ordered {
						return ready, false, nil
					}
				} else if err != nil {
					return nil, false, err
				}
				continue
			case err != nil && p.ctx.Err() != nil:
				return nil, false, p.ctx.Err()
			case err != nil:
				p.report.Failures = append(p.report.Failures, err)
				code := CodePrepare
				if held {
					code = CodeHeld
				}
				if err2 := p.later(it, it.Attempts, positive(r.AuthDelay, 15*time.Minute), problem(code, err)); err2 != nil && !lost(err2) {
					return nil, false, err2
				}
				if r.Ordered {
					return ready, false, nil
				}
				continue
			}
			it.Body = body
		}
		if len(it.Body)+limits.Envelope > limits.Bytes {
			msg := fmt.Errorf("the document is %d bytes; a submission holds %d", len(it.Body), limits.Bytes-limits.Envelope)
			if err := p.invalid(it, it.Attempts, problem(CodeTooLarge, msg)); lost(err) {
				if r.Ordered {
					return ready, false, nil
				}
			} else if err != nil {
				return nil, false, err
			}
			continue
		}
		ready = append(ready, it)
	}
	return ready, false, nil
}

// found records a row that a lookup showed to be at ETA already.
func (p *pass) found(it Item, s State) error {
	status := s.Status
	if status == "" || status == Pending {
		status = Submitted
	}
	u := Update{Status: status, Attempts: it.Attempts, Errors: s.Errors, UUID: s.UUID, LongID: s.LongID,
		SubmissionUUID: s.SubmissionUUID, Checked: true, Cancellation: s.Cancellation, Rejection: s.Rejection}
	if status == Submitted {
		u.NextAttempt = p.r.now().Add(orDefault(p.r.PollAfter, 30*time.Second))
	}
	return p.save(it, u)
}

type outcome struct {
	split    bool     // resend one by one
	resend   []Item   // the rows to resend
	stop     bool     // send no later rows (Ordered, after a lost claim)
	deferred bool     // some row was put off
	fail     *failure // the request failed
	err      error
}

// submit records the attempt, sends one batch and stores the answer. A row
// whose claim is gone is left out.
func (p *pass) submit(batch []Item) (outcome, error) {
	r := p.r
	// The body and the attempt are stored first: if the answer is lost, the
	// next pass looks the document up and resends these same bytes.
	var kept, sent []Item
	stop := false
	for _, it := range batch {
		err := p.save(it, Update{Status: Pending, Attempts: it.Attempts + 1, Body: it.Body, ClaimUntil: p.until()})
		if lost(err) {
			if stop = r.Ordered; stop {
				break
			}
			continue
		}
		if err != nil {
			return outcome{}, err
		}
		kept = append(kept, it)
		it.Attempts++
		sent = append(sent, it)
	}
	if len(sent) == 0 {
		return outcome{stop: stop}, nil
	}
	if err := p.ctx.Err(); err != nil {
		return outcome{}, err
	}
	out, err := p.deliver(kept, sent)
	out.stop = out.stop || stop || r.Ordered && p.lost
	return out, err
}

// deliver makes the request. batch holds the rows as they were and sent the
// same rows with this attempt counted.
func (p *pass) deliver(batch, sent []Item) (outcome, error) {
	r := p.r
	p.report.Sent += len(batch)
	if p.claimer != nil {
		for _, it := range sent {
			p.sending[it.ID] = true
		}
	}
	results, err := r.Transport.Submit(p.ctx, sent)
	if err != nil {
		if p.ctx.Err() != nil {
			return outcome{}, p.ctx.Err()
		}
		f := r.classify(err)
		p.report.Failures = append(p.report.Failures, err)
		// The rows the transport refused itself were not in the request.
		batch, ahead, own, saveErr := p.settleRefused(batch, results)
		if own.fail != nil && own.fail.holdsAll() { // their lookup says to stop
			f.code, f.delay, f.kind, err = own.fail.code, own.fail.delay, own.fail.kind, own.err
		}
		if f.rowFault() {
			if len(batch) == 0 {
				return own, saveErr
			}
			if len(batch) > 1 {
				// Nothing was accepted; undo the attempt before resending singly.
				out := outcome{split: true, deferred: own.deferred}
				for _, it := range batch {
					err := p.save(it, Update{Status: Pending, Attempts: it.Attempts, ClaimUntil: p.until()})
					switch {
					case lost(err):
						out.stop = out.stop || r.Ordered
						if err := p.after(err); err != nil {
							return outcome{}, errors.Join(saveErr, err)
						}
					case err != nil:
						return outcome{}, errors.Join(saveErr, err)
					case !out.stop:
						out.resend = append(out.resend, it)
					}
				}
				// In Ordered, no row may overtake a refused one left pending.
				if r.Ordered && ahead < len(batch) {
					out.stop, out.resend = true, out.resend[:min(ahead, len(out.resend))]
				}
				return out, saveErr
			}
			it := batch[0]
			out, err2 := p.refuse(it, it.Attempts > 0, it.Attempts+1,
				Update{Errors: problem(CodeRefused, err), Attempts: it.Attempts})
			out.deferred = out.deferred || own.deferred
			return out, errors.Join(saveErr, p.after(err2))
		}
		for _, it := range batch {
			attempts := it.Attempts + 1
			if f.undelivered {
				attempts = it.Attempts
			}
			delay := f.delay
			if delay == 0 {
				delay = r.backoff(it.Attempts + 1)
				var ae *eta.APIError
				if errors.As(err, &ae) {
					delay = max(delay, ae.RetryAfter)
				}
			}
			if err2 := p.after(p.later(it, attempts, delay, problem(f.code, err))); err2 != nil {
				return outcome{}, errors.Join(saveErr, err2)
			}
		}
		return outcome{deferred: true, fail: &f, err: err}, saveErr
	}

	byID := map[string]Result{}
	for _, res := range results {
		byID[res.ID] = res
	}
	var out outcome
	var saveErr error
	for _, it := range sent {
		res, ok := byID[it.ID]
		var err error
		switch {
		case ok && res.Accepted && res.UUID != "":
			err = p.save(it, Update{Status: Submitted, Attempts: it.Attempts, UUID: res.UUID, LongID: res.LongID,
				SubmissionUUID: res.SubmissionUUID, NextAttempt: r.now().Add(orDefault(r.PollAfter, 30*time.Second))})
		case ok && !res.Accepted:
			var o outcome
			o, err = p.refuse(it, it.Attempts > 1, it.Attempts,
				Update{Errors: reasons(res), Attempts: it.Attempts, SubmissionUUID: res.SubmissionUUID})
			out.deferred = out.deferred || o.deferred
			if o.fail != nil {
				out.fail, out.err = o.fail, o.err
			}
		default:
			out.deferred = true
			err = p.later(it, it.Attempts, r.backoff(it.Attempts),
				problem(CodeMissing, errors.New("ETA did not report this document")))
		}
		// Keep saving the other answers when one row fails.
		saveErr = errors.Join(saveErr, p.after(err))
	}
	return out, saveErr
}

// reasons is why a result refuses its row.
func reasons(res Result) []eta.FieldError {
	if len(res.Errors) == 0 {
		return []eta.FieldError{{Code: CodeRejected, Message: "refused without a reason"}}
	}
	return res.Errors
}

// settleRefused records the rows of a failed call that the Transport refused
// itself: they were not in the request, so this attempt does not count, and
// batch holds them as they were before it. It returns the other rows, how many
// of those precede the first refused row left pending or lost (all of them
// when none is), and what the refusals' lookups met.
func (p *pass) settleRefused(batch []Item, results []Result) (rest []Item, ahead int, out outcome, err error) {
	refused := map[string]Result{}
	for _, res := range results {
		if !res.Accepted {
			refused[res.ID] = res
		}
	}
	ahead = -1
	for _, it := range batch {
		res, ok := refused[it.ID]
		if !ok {
			rest = append(rest, it)
			continue
		}
		p.report.Sent--
		o, saved := p.refuse(it, it.Attempts > 0, it.Attempts,
			Update{Errors: reasons(res), Attempts: it.Attempts, SubmissionUUID: res.SubmissionUUID})
		if (o.deferred || lost(saved)) && ahead < 0 {
			ahead = len(rest)
		}
		out.deferred = out.deferred || o.deferred
		if o.fail != nil {
			out.fail, out.err = o.fail, o.err
		}
		err = errors.Join(err, p.after(saved))
	}
	if ahead < 0 {
		ahead = len(rest)
	}
	return rest, ahead, out, err
}

// refuse marks a row Invalid with u. If an earlier send may have delivered the
// document (sentBefore), ETA is asked first: a refusal then often only means it
// already has it. attempts is stored when that cannot be settled, so the next
// pass looks it up again.
func (p *pass) refuse(it Item, sentBefore bool, attempts int, u Update) (outcome, error) {
	lookuper, ok := p.r.Transport.(Lookuper)
	u.Status = Invalid
	if !ok || !sentBefore {
		return outcome{}, p.save(it, u)
	}
	if err := p.pace(); err != nil {
		return outcome{}, err
	}
	state, err := lookuper.Lookup(p.ctx, it)
	switch {
	case err == nil:
		return outcome{}, p.found(it, state)
	case errors.Is(err, ErrNotFound):
		return outcome{}, p.save(it, u)
	case p.ctx.Err() != nil:
		return outcome{}, p.ctx.Err()
	}
	f := p.r.classify(err)
	if !f.holdsAll() {
		f.code, f.delay = CodeLookupFailed, positive(f.delay, positive(p.r.RetryDelay, time.Minute))
	}
	p.report.Failures = append(p.report.Failures, err)
	out := outcome{deferred: true}
	if f.holdsAll() {
		out.fail, out.err = &f, err
	}
	return out, p.later(it, attempts, f.delay, problem(f.code, err))
}

// poll asks ETA about rows and records the answers.
func (p *pass) poll(due []Item) error {
	r := p.r
	if err := p.ctx.Err(); err != nil {
		return err
	}
	for i, it := range due {
		if err := p.pace(); err != nil {
			return err
		}
		state, err := r.Transport.Status(p.ctx, it)
		if err != nil {
			if p.ctx.Err() != nil {
				return p.ctx.Err()
			}
			p.report.Failures = append(p.report.Failures, err)
			f := r.classify(err)
			retry := positive(r.RetryDelay, time.Minute)
			// A missing document is this row's problem; a refusal of access is everyone's.
			if f.holdsAll() && f.kind != eta.KindNotFound {
				for _, rest := range due[i:] {
					if err2 := p.after(p.later(rest, rest.Attempts, f.delay, problem(f.code, err))); err2 != nil {
						return err2
					}
				}
				return nil
			}
			if err2 := p.after(p.later(it, it.Attempts, retry, problem(CodeStatusFailed, err))); err2 != nil {
				return err2
			}
			continue
		}
		p.report.Polled++
		status := it.Status
		switch state.Status {
		case Valid, Invalid, Rejected, Cancelled:
			status = state.Status
		}
		u := Update{Status: status, Attempts: it.Attempts, Errors: state.Errors, UUID: state.UUID, LongID: state.LongID,
			SubmissionUUID: state.SubmissionUUID, Checked: true, Cancellation: state.Cancellation, Rejection: state.Rejection}
		if status == Submitted {
			u.NextAttempt = r.now().Add(orDefault(r.PollAfter, 30*time.Second))
		}
		if err := p.after(p.save(it, u)); err != nil {
			return err
		}
	}
	return nil
}
