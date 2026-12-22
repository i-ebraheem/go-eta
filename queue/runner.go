package queue

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/i-ebraheem/go-eta"
)

// Runner makes one submit-and-poll pass at a time. Zero values of the tuning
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

// pass is the state of one RunOnce.
type pass struct {
	r      *Runner
	ctx    context.Context
	report *Report
}

// save writes u even when the context has just ended, so that an answer
// already received is not lost.
func (p *pass) save(it Item, u Update) error {
	u.At = p.r.now()
	if err := p.r.Store.Save(context.WithoutCancel(p.ctx), it.ID, u); err != nil {
		return fmt.Errorf("save row %s: %w", it.ID, err)
	}
	if from := it.Status; u.Status != from && from != "" {
		p.report.Changes = append(p.report.Changes, Change{ID: it.ID, From: from, To: u.Status})
	}
	return nil
}

// later defers a row without changing its status.
func (p *pass) later(it Item, attempts int, delay time.Duration, errs []eta.FieldError) error {
	p.report.Deferred++
	return p.save(it, Update{Status: it.Status, Attempts: attempts, NextAttempt: p.r.now().Add(delay), Errors: errs})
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
// context or ErrBusy. Rows are handled one pass at a time per Runner; nothing
// guards against a second Runner or process over the same rows.
func (r *Runner) RunOnce(ctx context.Context) (Report, error) {
	var report Report
	if r.Store == nil || r.Transport == nil {
		return report, errors.New("queue: Store and Transport are required")
	}
	if !r.mu.TryLock() {
		return report, ErrBusy
	}
	defer r.mu.Unlock()
	p := &pass{r: r, ctx: ctx, report: &report}
	blocked, err := p.send()
	if err == nil && !blocked {
		err = p.poll()
	}
	if err == nil {
		err = ctx.Err()
	}
	return report, err
}

// send submits the due rows. blocked means ETA refused access or asked to slow
// down, so the pass must not poll either.
func (p *pass) send() (blocked bool, err error) {
	r := p.r
	if err := p.ctx.Err(); err != nil {
		return false, err
	}
	items, err := r.Store.Due(p.ctx, positive(r.DueLimit, 500))
	if err != nil {
		return false, fmt.Errorf("load due rows: %w", err)
	}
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
			singles := make([][]Item, len(batch))
			for i := range batch {
				singles[i] = batch[i : i+1]
			}
			batches = append(singles, batches...)
		case out.fail == nil:
			if out.deferred && r.Ordered {
				return false, nil
			}
		case out.fail.holdsAll():
			if !r.Ordered { // in Ordered mode the first deferred row blocks the rest
				for _, rest := range batches {
					for _, it := range rest {
						if err := p.later(it, it.Attempts, out.fail.delay, problem(out.fail.code, out.err)); err != nil {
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

// collect looks up rows that may already have arrived, prepares missing bodies
// and returns the rows to send, in order.
func (p *pass) collect(items []Item) (ready []Item, blocked bool, err error) {
	r := p.r
	limits := r.limits()
	lookuper, canLookup := r.Transport.(Lookuper)
	now := r.now()
	held := false // Prepare reported a problem of every row
	for i, it := range items {
		if err := p.ctx.Err(); err != nil {
			return nil, false, err
		}
		if it.Status == "" {
			it.Status = Pending
		}
		if it.Status != Pending {
			continue
		}
		if it.NextAttempt.After(now) {
			if r.Ordered {
				break
			}
			continue
		}
		if it.Attempts > 0 && canLookup {
			if err := p.pace(); err != nil {
				return nil, false, err
			}
			state, err := lookuper.Lookup(p.ctx, it)
			switch {
			case err == nil:
				if err := p.found(it, state); err != nil {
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
				if err2 := p.later(it, it.Attempts, f.delay, problem(f.code, err)); err2 != nil {
					return nil, false, err2
				}
				if f.holdsAll() {
					if !r.Ordered {
						for _, rest := range append(ready, items[i+1:]...) {
							if rest.Status != "" && rest.Status != Pending || rest.NextAttempt.After(now) {
								continue
							}
							rest.Status = Pending
							if err2 := p.later(rest, rest.Attempts, f.delay, problem(f.code, err)); err2 != nil {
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
		if len(it.Body) == 0 {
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
				if err := p.invalid(it, it.Attempts, fields); err != nil {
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
				if err2 := p.later(it, it.Attempts, positive(r.AuthDelay, 15*time.Minute), problem(code, err)); err2 != nil {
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
			if err := p.invalid(it, it.Attempts, problem(CodeTooLarge, msg)); err != nil {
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
		SubmissionUUID: s.SubmissionUUID, Checked: true}
	if status == Submitted {
		u.NextAttempt = p.r.now().Add(orDefault(p.r.PollAfter, 30*time.Second))
	}
	return p.save(it, u)
}

type outcome struct {
	split    bool     // resend the batch one by one
	deferred bool     // some row was put off
	fail     *failure // the request failed
	err      error
}

// submit records the attempt, sends one batch and stores the answer.
func (p *pass) submit(batch []Item) (outcome, error) {
	r := p.r
	// The body and the attempt are stored first: if the answer is lost, the
	// next pass looks the document up and resends these same bytes.
	sent := make([]Item, len(batch))
	for i, it := range batch {
		if err := p.save(it, Update{Status: Pending, Attempts: it.Attempts + 1, Body: it.Body}); err != nil {
			return outcome{}, err
		}
		sent[i] = it
		sent[i].Attempts++
	}
	if err := p.ctx.Err(); err != nil {
		return outcome{}, err
	}
	p.report.Sent += len(batch)
	results, err := r.Transport.Submit(p.ctx, sent)
	if err != nil {
		if p.ctx.Err() != nil {
			return outcome{}, p.ctx.Err()
		}
		f := r.classify(err)
		p.report.Failures = append(p.report.Failures, err)
		if f.rowFault() {
			if len(batch) > 1 {
				// Nothing was accepted; undo the attempt before resending singly.
				for _, it := range batch {
					if err := p.save(it, Update{Status: Pending, Attempts: it.Attempts}); err != nil {
						return outcome{}, err
					}
				}
				return outcome{split: true}, nil
			}
			it := batch[0]
			return p.refuse(it, it.Attempts+1, Update{Errors: problem(CodeRefused, err), Attempts: it.Attempts})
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
			if err2 := p.later(it, attempts, delay, problem(f.code, err)); err2 != nil {
				return outcome{}, err2
			}
		}
		return outcome{deferred: true, fail: &f, err: err}, nil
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
			errs := res.Errors
			if len(errs) == 0 {
				errs = []eta.FieldError{{Code: CodeRejected, Message: "refused by ETA without a reason"}}
			}
			var o outcome
			o, err = p.refuse(it, it.Attempts, Update{Errors: errs, Attempts: it.Attempts, SubmissionUUID: res.SubmissionUUID})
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
		saveErr = errors.Join(saveErr, err)
	}
	return out, saveErr
}

// refuse marks a row Invalid with u. If an earlier send may have delivered the
// document (attempts counts the sends including this one), ETA is asked first:
// a refusal then often only means it already has it. attempts is stored when
// that cannot be settled, so the next pass looks it up again.
func (p *pass) refuse(it Item, attempts int, u Update) (outcome, error) {
	lookuper, ok := p.r.Transport.(Lookuper)
	u.Status = Invalid
	if !ok || attempts <= 1 {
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

func (p *pass) poll() error {
	r := p.r
	if err := p.ctx.Err(); err != nil {
		return err
	}
	limit := positive(r.PollLimit, 20)
	items, err := r.Store.ToPoll(p.ctx, limit)
	if err != nil {
		return fmt.Errorf("load rows to poll: %w", err)
	}
	now := r.now()
	due := items[:0:0]
	for _, it := range items {
		if it.Status != Pending && !it.NextAttempt.After(now) && len(due) < limit {
			due = append(due, it)
		}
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
					if err2 := p.later(rest, rest.Attempts, f.delay, problem(f.code, err)); err2 != nil {
						return err2
					}
				}
				return nil
			}
			if err2 := p.later(it, it.Attempts, retry, problem(CodeStatusFailed, err)); err2 != nil {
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
			SubmissionUUID: state.SubmissionUUID, Checked: true}
		if status == Submitted {
			u.NextAttempt = r.now().Add(orDefault(r.PollAfter, 30*time.Second))
		}
		if err := p.save(it, u); err != nil {
			return err
		}
	}
	return nil
}
