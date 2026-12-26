package turnrecord

import (
	"crypto/sha256"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
)

// Person includes the display name at the time of the answer.
type Person struct {
	Issuer  string `json:"issuer"`
	Subject string `json:"subject"`
	Name    string `json:"name,omitempty"`
}

// Answer is the user's message and the input to deliver to the runner.
type Answer struct {
	OptionID string
	Reply    json.RawMessage
	Message  json.RawMessage
	By       *Person
}

// AnswerIdentity identifies retries by the original message and the sender's stable identity.
// A retry can arrive after the next request has become the oldest one.
func AnswerIdentity(message json.RawMessage, by *Person) (string, []byte, error) {
	id, err := messageID(message)
	if err != nil || id == "" {
		return "", nil, errors.New("missing answer message ID")
	}
	var sender [2]string
	if by != nil {
		sender = [2]string{by.Issuer, by.Subject}
	}
	prefix, _ := json.Marshal(sender)
	canonical, err := jsontext.AppendFormat(prefix, message, jsontext.ReorderRawObjects(true))
	if err != nil {
		return "", nil, err
	}
	digest := sha256.Sum256(canonical)
	return id, digest[:], nil
}

func messageID(message json.RawMessage) (string, error) {
	var sent struct {
		ID string `json:"messageId"`
	}
	err := json.Unmarshal(message, &sent)
	return sent.ID, err
}

// Validate checks the input to deliver. The API validates the user's
// choice against the options or surface of the addressed request.
func (a Answer) Validate() error {
	if a.OptionID != "" && a.Reply == nil {
		return nil
	}
	if a.OptionID != "" || a.Reply == nil {
		return errors.New("expected an approval option or a surface reply")
	}
	_, err := surfaceReply(a.Reply)
	return err
}

// Accept records a user's answer without resolving the runner's request.
// An approval shows the message immediately. A surface waits for confirmation.
func (r *Record) Accept(id string, answer Answer) error {
	return r.accept(id, answer, false)
}

// MergeAnswers imports answers committed since the last checkpoint. The
// stored approval already shows its answer, so it needs no second write.
func (r *Record) MergeAnswers(open []Request) (int64, error) {
	var added int64
	for _, stored := range open {
		q := r.requests[stored.ID]
		if q == nil || q.Resolved || stored.Resolved || q.Surface != stored.Surface ||
			q.ItemSeq != stored.ItemSeq || !sameJSON(q.Question, stored.Question) {
			return 0, conflict(stored.ID)
		}
		if stored.Pending() {
			if q.Waiting() {
				added++
			}
			if err := r.accept(stored.ID, stored.Answer, true); err != nil {
				return 0, err
			}
		}
		if q.AnswerMessageID != stored.AnswerMessageID {
			return 0, conflict(stored.ID)
		}
	}
	return added, nil
}

func (r *Record) accept(id string, answer Answer, saved bool) error {
	q := r.requests[id]
	if q == nil || q.Resolved || (q.Surface == "") != (answer.OptionID != "") {
		return conflict(id)
	}
	if err := answer.Validate(); err != nil {
		return err
	}
	var mid string
	if answer.Message != nil {
		var err error
		if mid, err = messageID(answer.Message); err != nil {
			return err
		}
	}
	if q.Answered() {
		if !q.Answer.same(answer) {
			return conflict(id)
		}
		return nil
	}
	if q.Surface == "" {
		shown := r.items[q.ItemSeq-1]
		if answer.show(shown, q.Seq) {
			if saved {
				shown.bodies = nil
			} else {
				r.edited(shown, "answer", "answered_by")
			}
		}
	}
	q.Answer, q.AnswerMessageID = answer, mid
	return nil
}

func (a Answer) same(b Answer) bool {
	return a.OptionID == b.OptionID && sameJSON(a.Reply, b.Reply) && sameJSON(a.Message, b.Message) &&
		(a.By == b.By || a.By != nil && b.By != nil && a.By.Issuer == b.By.Issuer && a.By.Subject == b.By.Subject)
}

// show puts the answer on the item. No event tells of an answer, but each
// request has only one, so its body goes by the event that opened it.
func (a Answer) show(it *item, asked uint64) bool {
	if a.Message != nil {
		it.keep(asked, "answer", a.Message)
	}
	if a.By != nil {
		by, _ := json.Marshal(a.By)
		it.keep(asked, "answered_by", by)
	}
	return a.Message != nil || a.By != nil
}

// ApplyApproval verifies the original question and emits only the answer
// fields. Runner confirmation later changes the header independently.
func (a Answer) ApplyApproval(q Request, saved Item) (Change, error) {
	r := New()
	r.items = make([]*item, saved.Seq-1, saved.Seq)
	if err := r.restoreItem(saved); err != nil {
		return Change{}, err
	}
	it := r.items[saved.Seq-1]
	if it.kind != itemApproval || a.OptionID == "" || a.Reply != nil {
		return Change{}, ErrConflict
	}
	got, err := itemID(it.fields)
	if err != nil || got != q.ID || !q.matchesApproval(it) {
		return Change{}, fmt.Errorf("%w: approval item", ErrConflict)
	}
	a.show(it, q.Seq)
	it.changed = map[string]bool{"answer": true, "answered_by": true}
	return it.change(true)
}
