package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/store"
	"aviary/supervisor/internal/turnrecord"
)

func turnAddress(ctx context.Context, session, turn string) string {
	return addressIn(ctx) + "/a2a/agents/" + agentOf(ctx).ID.String() + "/sessions/" + session + "/turns/" + turn
}

// linked returns the part that links the body of a value: the value itself, or
// the bytes that it is the base64 of.
func linked(base string, item int, b v1.Body, mediaType string, decode bool) *a2a.Part {
	link := base + "/bodies/" + url.PathEscape(b.ID) + "?end=" + strconv.FormatInt(b.End, 10)
	if decode {
		link += "&decode=base64"
	}
	name := strings.ReplaceAll(strings.Trim(b.At, "/"), "/", "-")
	if item > 0 {
		name = strconv.Itoa(item) + "-" + name
	}
	return &a2a.Part{Content: a2a.URL(link), MediaType: mediaType, Filename: name}
}

func mediaOf(b v1.Body) string {
	switch {
	case b.JSON && b.Field() == "messages":
		return a2uiType
	case b.JSON:
		return "application/json"
	}
	return "text/plain"
}

// links returns the parts that have the rest of the fields, after a notice, or
// none if the item has them whole.
func links(base string, item turnrecord.Item, fields ...string) []*a2a.Part {
	excerpts, _ := item.Excerpts("")
	return linksOf(base, excerpts, fields...)
}

func linksOf(base string, excerpts []v1.Excerpt, fields ...string) []*a2a.Part {
	var parts []*a2a.Part
	for _, e := range excerpts {
		if slices.Contains(fields, e.Field()) {
			parts = append(parts, linked(base, e.Item, e.Body, mediaOf(e.Body), false))
		}
	}
	if parts != nil {
		parts = append([]*a2a.Part{a2a.NewTextPart("\nPreview only. Read the linked files for the complete content.")}, parts...)
	}
	return parts
}

// saidIn returns the parts of a message of the agent.
func saidIn(base string, item turnrecord.Item) []*a2a.Part {
	var said struct {
		Text    string
		Content []json.RawMessage
	}
	// The items are the Supervisor's own records.
	_ = json.Unmarshal(item.Item, &said)
	if said.Content == nil {
		if said.Text == "" {
			return nil
		}
		return append([]*a2a.Part{a2a.NewTextPart(said.Text)}, links(base, item, "text")...)
	}
	var parts []*a2a.Part
	for n, block := range said.Content {
		parts = append(parts, blockIn(base, item.Seq, block, item.Bodies, "/content/"+strconv.Itoa(n))...)
	}
	return parts
}

// blockIn returns the parts for a block of content at the place, of which the
// bodies may have a part. The bytes of a file are a link then.
func blockIn(base string, item int, block json.RawMessage, bodies []v1.Body, at string) []*a2a.Part {
	var rest []v1.Body
	for _, b := range bodies {
		if b.At == at || strings.HasPrefix(b.At, at+"/") {
			rest = append(rest, b)
		}
	}
	if rest == nil {
		return []*a2a.Part{partOf(block)}
	}
	var sent struct {
		Type, MimeType string
		Resource       struct{ MimeType, URI string }
	}
	_ = json.Unmarshal(block, &sent)
	if len(rest) == 1 {
		media := sent.Type == "image" || sent.Type == "audio"
		switch b := rest[0]; b.At {
		case at + "/data":
			if media {
				return []*a2a.Part{linked(base, item, b, sent.MimeType, true)}
			}
		case at + "/resource/blob", at + "/resource/text":
			part := linked(base, item, b, sent.Resource.MimeType, strings.HasSuffix(b.At, "blob"))
			part.Filename = path.Base(sent.Resource.URI)
			return []*a2a.Part{part}
		}
	}
	var parts []*a2a.Part
	if string(block) != "null" {
		parts = append(parts, partOf(block))
	}
	excerpts := make([]v1.Excerpt, len(rest))
	for i, b := range rest {
		excerpts[i] = v1.Excerpt{Item: item, Body: b}
	}
	return append(parts, linksOf(base, excerpts, "content")...)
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
		var page []turnrecord.Item
		if err == nil {
			var session store.Session
			session, err = a.bodySession(r)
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
		for _, item := range page {
			parts := saidIn(base, item)
			if surfaces {
				parts = drawnIn(base, item)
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
			after = int64(item.Seq)
		}
		if len(page) < store.CardItemLimit {
			break
		}
	}
	send([]byte("]"))
	return nil
}
