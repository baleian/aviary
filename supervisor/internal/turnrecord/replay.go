package turnrecord

import (
	"fmt"
	"maps"
	"slices"
)

// CheckReplay compares a runner replay at the saved position with this
// record. The runner cannot replay the user's original message or identity.
// On success continue from the saved record, which still has both.
func (r *Record) CheckReplay(replay *Record) error {
	if len(r.items) != len(replay.items) || len(r.asked) != len(replay.asked) {
		return fmt.Errorf("%w: different item or request count", ErrConflict)
	}
	for i, q := range r.asked {
		other := replay.asked[i]
		if q.ID != other.ID || q.Surface != other.Surface || q.ItemSeq != other.ItemSeq ||
			q.Resolved != other.Resolved || q.Cancelled != other.Cancelled || !sameValue(q.Question, other.Question) {
			return conflict(q.ID)
		}
		if other.Answered() && (q.AnswerMessageID != other.AnswerMessageID || !q.Answer.same(other.Answer)) {
			return conflict(q.ID)
		}
	}
	for i, saved := range r.items {
		if saved == nil || replay.items[i] == nil || !saved.matchesReplay(replay.items[i]) {
			return fmt.Errorf("%w: item %d", ErrConflict, i+1)
		}
	}
	return nil
}

func (it *item) matchesReplay(other *item) bool {
	if it.kind != other.kind || it.discarded != 0 || other.discarded != 0 {
		return false
	}
	fields := it.fields
	switch it.kind {
	case itemMessage, itemThought:
		return sameValue(it.messageID, other.messageID) && it.text.String() == other.text.String() &&
			slices.EqualFunc(it.blocks, other.blocks, sameValue)
	case itemSurface:
		if it.asked != other.asked || !slices.EqualFunc(it.messages, other.messages, sameValue) {
			return false
		}
	case itemApproval, itemAnswer:
		if other.fields["answer"] == nil && other.fields["answered_by"] == nil {
			fields = maps.Clone(fields)
			delete(fields, "answer")
			delete(fields, "answered_by")
		}
	}
	return maps.EqualFunc(fields, other.fields, sameValue)
}
