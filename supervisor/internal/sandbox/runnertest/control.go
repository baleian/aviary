package runnertest

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/google/uuid"
)

type owner struct {
	Session string `json:"session_id"`
	Turn    string `json:"turn_id"`
	Seq     int    `json:"turn_seq"`
	Writer  int64  `json:"control_seq"`
}

type execution struct {
	Owner owner  `json:"owner"`
	ID    string `json:"execution_id"`
}

type control struct {
	session   string
	execution execution
	held      *Turn
	aborted   bool
}

// Activations counts attempts, including rejected and duplicate commands.
func (rs *Runners) Activations() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.activations
}

func (rn *Runner) command(w http.ResponseWriter, r *http.Request) {
	var commands map[string]json.RawMessage
	if json.NewDecoder(r.Body).Decode(&commands) != nil || len(commands) != 1 {
		w.WriteHeader(400)
		return
	}
	var op string
	var raw json.RawMessage
	for op, raw = range commands {
	}
	switch op {
	case "session_events", "stop_work", "confirm_session", "answer_session_approval":
		if rn.runners.SessionControl != nil {
			rn.runners.SessionControl(w, r, op, raw)
			return
		}
	}
	var cmd struct {
		execution
		Target       execution `json:"execution"`
		Input, Reply json.RawMessage
		Fresh        bool
		Request      string
		Option       string `json:"option_id"`
		After        int
		Through      int
		KillAfter    int64 `json:"kill_after_milliseconds"`
	}
	if json.Unmarshal(raw, &cmd) != nil {
		w.WriteHeader(400)
		return
	}
	if cmd.Target.ID != "" {
		cmd.execution = cmd.Target
	}
	if op == "activate" {
		rn.runners.mu.Lock()
		rn.runners.activations++
		rn.runners.mu.Unlock()
	}
	var stream *Turn
	rn.mu.Lock()
	defer func() {
		rn.mu.Unlock()
		if stream != nil {
			stream.stream(w, r, cmd.After)
		}
	}()
	c := &rn.control
	conflict := func(reason string) { answer(w, 409, map[string]string{"reason": reason}) }
	if op == "stop_earlier" {
		if !rn.stopEarlier(raw) {
			conflict("session_mismatch")
			return
		}
		w.WriteHeader(204)
		return
	}
	if c.session != "" && c.session != cmd.Owner.Session {
		conflict("session_mismatch")
		return
	}
	if op == "prepare" {
		t := rn.input(cmd.Owner.Turn, cmd.Input)
		if t == nil {
			answer(w, 400, map[string]string{"reason": "invalid_request"})
			return
		}
		t.Fresh = cmd.Fresh
		previous := c.execution.Owner
		switch {
		case cmd.Owner.Seq < previous.Seq:
			conflict("stale_turn")
			return
		case cmd.Owner.Seq == previous.Seq && cmd.Owner.Turn != previous.Turn:
			conflict("turn_conflict")
			return
		case cmd.Owner.Seq == previous.Seq && cmd.Owner.Writer < previous.Writer:
			conflict("stale_control")
			return
		case cmd.Owner == previous:
			original := c.held
			if original == nil {
				original = rn.turn
			}
			if original != nil && original.fingerprint != t.fingerprint {
				conflict("input_conflict")
				return
			}
		case cmd.Owner.Seq > previous.Seq && (c.held != nil || rn.turn != nil && !rn.turn.over()):
			answer(w, 409, map[string]any{"reason": "busy", "current": c.execution})
			return
		default:
			*c = control{session: cmd.Owner.Session, execution: execution{cmd.Owner, uuid.NewString()}, held: t}
		}
	} else {
		current := c.execution.Owner
		switch {
		case current.Turn != cmd.Owner.Turn:
			answer(w, 404, map[string]string{"reason": "execution_missing"})
			return
		case c.execution.ID != cmd.ID:
			conflict("execution_mismatch")
			return
		case cmd.Owner.Writer < current.Writer:
			conflict("stale_control")
			return
		case cmd.Owner.Writer > current.Writer:
			if op != "adopt" {
				conflict("adopt_required")
				return
			}
			c.execution.Owner = cmd.Owner
			if rn.turn != nil {
				rn.turn.Cut()
			}
		}
	}
	if op == "activate" {
		if c.aborted {
			conflict("aborted")
			return
		}
		if c.held != nil {
			rn.turn, c.held = c.held, nil
			rn.turn.Progress()
			rn.runners.mu.Lock()
			rn.runners.given = append(rn.runners.given, rn.turn)
			rn.runners.mu.Unlock()
		}
	}
	state, after, through, generated := "prepared", 0, 0, 0
	var stalled time.Duration
	var digest [sha256.Size]byte
	waiting := []string{}
	if op == "stop" && c.held != nil {
		c.held, c.aborted = nil, true
	}
	switch {
	case c.aborted:
		state = "aborted"
	case c.held == nil:
		t := rn.turn
		t.mu.Lock()
		defer t.mu.Unlock()
		through = len(t.events)
		switch op {
		case "events":
			if cmd.After < t.confirmed {
				conflict("replay_gap")
				return
			}
			if cmd.After > through {
				conflict("replay_ahead")
				return
			}
			stream = t
			return
		case "confirm":
			if cmd.Through > through {
				conflict("replay_ahead")
				return
			}
			t.confirm(cmd.Through)
			w.WriteHeader(204)
			return
		case "stop":
			t.stops++
			time.AfterFunc(time.Duration(cmd.KillAfter)*time.Millisecond, t.kill)
		case "answer_approval":
			t.answers = append(t.answers, [2]string{cmd.Request, cmd.Option})
			w.WriteHeader(204)
			return
		case "answer_surface":
			t.replies = append(t.replies, reply{cmd.Request, cmd.Reply})
			w.WriteHeader(204)
			return
		}
		after, digest = t.confirmed, t.digest
		for _, e := range t.events {
			generated += len(e.name) + len(e.data)
		}
		state = "active"
		if t.stops > 0 {
			state = "stopping"
		}
		if t.ended {
			state = "finished"
		}
		if state == "active" {
			waiting = append(waiting, t.waiting...)
			if len(waiting) == 0 {
				stalled = time.Since(t.progressed)
			}
		}
	}
	answer(w, 200, map[string]any{"execution": c.execution, "state": state, "after": after, "digest": hex.EncodeToString(digest[:]), "through": through, "generation": map[string]int{"bytes": generated}, "stalled_milliseconds": stalled.Milliseconds(), "waiting": waiting})
}

// confirm drops the events through a position, of which the runner keeps only
// the digest. The caller holds t.mu.
func (t *Turn) confirm(through int) {
	for ; t.confirmed < through; t.confirmed++ {
		e := t.events[t.confirmed]
		history := binary.BigEndian.AppendUint64(t.digest[:], uint64(t.confirmed+1))
		history = binary.BigEndian.AppendUint64(history, uint64(len(e.name)))
		t.digest = sha256.Sum256(append(append(history, e.name...), e.data...))
	}
}

// stopEarlier stops what the runner still has of the session's turns before
// the one that the command names. It reports whether the session is its own.
// The caller holds mu.
func (rn *Runner) stopEarlier(raw json.RawMessage) bool {
	var ended struct {
		Session   string `json:"session_id"`
		Seq       int    `json:"turn_seq"`
		KillAfter int64  `json:"kill_after_milliseconds"`
	}
	c := &rn.control
	if json.Unmarshal(raw, &ended) != nil || c.session != "" && c.session != ended.Session {
		return false
	}
	if c.execution.Owner.Seq >= ended.Seq {
		return true
	}
	if c.held != nil {
		c.held, c.aborted = nil, true
	} else if t := rn.turn; t != nil && !t.over() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.stops++
		t.left = true
		time.AfterFunc(time.Duration(ended.KillAfter)*time.Millisecond, t.kill)
	}
	return true
}
