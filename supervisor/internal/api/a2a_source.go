package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func turnAddress(ctx context.Context, session, turn string) string {
	return addressIn(ctx) + "/a2a/agents/" + agentOf(ctx).ID.String() + "/sessions/" + session + "/turns/" + turn
}

func sourcePart(base string, ref v1.Excerpt) *a2a.Part {
	link := fmt.Sprintf("%s/source?item=%d&field=%s&generation=%d&end=%d", base, ref.Item, url.QueryEscape(ref.Field), ref.Generation, ref.End)
	media := sourceMedia(ref.Format)
	if ref.Field == "messages" {
		media = a2uiType
	}
	return &a2a.Part{Content: a2a.URL(link), MediaType: media, Filename: fmt.Sprintf("%d-%s", ref.Item, ref.Field)}
}

func sourceMedia(format string) string {
	switch format {
	case turnrecord.UTF8:
		return "text/plain"
	case turnrecord.JSON:
		return "application/json"
	case turnrecord.Blocks:
		return "application/x-ndjson"
	default:
		return "application/octet-stream"
	}
}

// Earlier public messages are immutable. A surface can still change,
// so its index is pinned to the same revision as the item page.
func (a *api) readMessages(w http.ResponseWriter, r *http.Request) error {
	ctx := r.Context()
	id, err := pathID(r, "turn")
	if err != nil {
		return err
	}
	after, err := strconv.ParseInt(r.URL.Query().Get("after"), 10, 32)
	if err != nil || after < 0 {
		return invalid("specify the first item")
	}
	name := "messages.json"
	before, err := strconv.ParseInt(r.URL.Query().Get("before"), 10, 32)
	var revision int64
	surfaces := r.URL.Query().Has("revision")
	if surfaces {
		name = "surfaces.json"
		revision, err = strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
		if err != nil || revision < 0 {
			return invalid("specify the surface revision")
		}
	} else if err != nil || after >= before {
		return invalid("specify the message interval")
	}
	done, err := a.download(ctx, -1)
	if err != nil {
		return err
	}
	defer done()
	var base string
	first := true
	send := func(data []byte) {
		if _, err := (transfer{w}).Write(data); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	for {
		release, err := a.store.Request(ctx, personOf(ctx), false)
		var page [][]v1.Excerpt
		if err == nil {
			var session store.Session
			session, err = a.sourceSession(r)
			if err == nil {
				base = turnAddress(ctx, session.ID.String(), id.String())
				if surfaces {
					page, err = a.store.PublicSurfaces(ctx, session.ID, id, int(after), revision)
				} else {
					page, err = a.store.PublicMessages(ctx, session.ID, id, int(after), int(before))
				}
			}
			release()
		}
		if err != nil {
			if !first {
				panic(http.ErrAbortHandler)
			}
			return err
		}
		if first {
			if len(page) == 0 {
				return errNotFound
			}
			w.Header().Set("Cache-Control", "private, no-store")
			asDownload(w, name, "application/json")
			if r.Method == http.MethodHead {
				return nil
			}
			send([]byte("["))
		}
		for _, refs := range page {
			var parts []*a2a.Part
			for _, ref := range refs {
				parts = append(parts, sourcePart(base, ref))
			}
			data, err := json.Marshal(parts)
			if err != nil {
				panic(http.ErrAbortHandler)
			}
			if !first {
				send([]byte(","))
			}
			send(data)
			first = false
			after = int64(refs[0].Item)
		}
		if len(page) < store.CardItemLimit {
			break
		}
	}
	send([]byte("]"))
	return nil
}
