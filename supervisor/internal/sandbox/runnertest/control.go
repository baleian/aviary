package runnertest

import (
	"encoding/json"
	"net/http"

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
	var cmd struct {
		execution
		Target        execution `json:"execution"`
		Parent, Child string
		Input, Reply  json.RawMessage
		Request       string
		Option        string `json:"option_id"`
		After         int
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
	if op == "fork" {
		if c.session != "" && c.session != cmd.Parent && c.session != cmd.Child {
			conflict("session_mismatch")
			return
		}
		if c.session != cmd.Child {
			*c = control{session: cmd.Child}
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
			rn.runners.mu.Lock()
			rn.runners.given = append(rn.runners.given, rn.turn)
			rn.runners.mu.Unlock()
		}
	}
	state, through, generated := "prepared", 0, 0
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
			if cmd.After > through {
				conflict("replay_ahead")
				return
			}
			stream = t
			return
		case "stop":
			t.stops++
		case "answer_approval":
			t.answers = append(t.answers, [2]string{cmd.Request, cmd.Option})
			w.WriteHeader(204)
			return
		case "answer_surface":
			t.replies = append(t.replies, reply{cmd.Request, cmd.Reply})
			w.WriteHeader(204)
			return
		}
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
		}
	}
	answer(w, 200, map[string]any{"execution": c.execution, "state": state, "after": 0, "through": through, "generation": map[string]int{"bytes": generated}, "waiting": waiting})
}
