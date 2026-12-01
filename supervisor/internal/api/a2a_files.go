package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/google/uuid"

	"aviary/supervisor/internal/driver"
	"aviary/supervisor/internal/objects"
	"aviary/supervisor/store"
)

// maxLinks is how many files elsewhere a message names at most.
const maxLinks = 32

// addressKey is the context key of the address at which the client of an A2A
// request reaches the API.
type addressKey struct{}

func addressIn(ctx context.Context) string {
	address, _ := ctx.Value(addressKey{}).(string)
	return address
}

// attachmentsAt returns the address below which the attachments of the API
// at the address are read.
func attachmentsAt(address string) string {
	return address + "/v1/attachments/"
}

// carried is what a message that starts a task carries: its text, its files,
// and the action of a button on a surface of an earlier task, if it reports
// one.
type carried struct {
	text string
	// action is the action, on the surface of the task that the message
	// refers to. Whether that task has such a surface is not checked.
	action *acted
	// files are the files that the message has in it and the attachments of
	// its session that it names, in the message's order.
	files []file
	// links are the files elsewhere that the message names.
	links []store.Link
}

// file is a file that a message has in it, or an attachment that it names.
type file struct {
	// attachment is the ID of the attachment, or uuid.Nil for a file that
	// the message has in it.
	attachment      uuid.UUID
	name, mediaType string
	content         []byte
}

// carriedBy returns what the message carries: its text parts as one text,
// with a blank line between them, its file parts, and the action that a
// part reports with an A2UI message. A file part has the file in it, or
// names it by its address: an attachment of the API by the address at which
// it is read, or by that address's path alone, or a file elsewhere. It
// returns an A2A error for a message that carries what the agents do not
// take.
func (h a2aHandler) carriedBy(ctx context.Context, message *a2a.Message) (carried, error) {
	var sent carried
	var texts []string
	// said is what the button of the message's action says that its press
	// means, if it says so.
	var said string
	attachments := attachmentsAt(addressIn(ctx))
	for _, part := range message.Parts {
		switch content := part.Content.(type) {
		case a2a.Text:
			if content != "" {
				texts = append(texts, string(content))
			}
		case a2a.Raw:
			name := fileName(part.Filename)
			if name == "" {
				name = "file"
			}
			sent.files = append(sent.files, file{name: name, mediaType: mediaType(part.MediaType), content: content})
		case a2a.URL:
			id, ours := strings.CutPrefix(string(content), attachments)
			if !ours {
				// A client behind a proxy may not know the API's address.
				id, ours = strings.CutPrefix(string(content), attachmentsAt(""))
			}
			if ours {
				attachment, err := uuid.Parse(id)
				switch {
				case err != nil:
					return carried{}, a2a.NewError(a2a.ErrInvalidParams, "a file's url is not the address of an attachment")
				case attachment == uuid.Nil:
					// The nil ID marks a file that a message has in it.
					return carried{}, errUnattached
				}
				sent.files = append(sent.files, file{attachment: attachment})
				continue
			}
			at, err := url.Parse(string(content))
			if err != nil || at.Host == "" || (at.Scheme != "http" && at.Scheme != "https") {
				return carried{}, a2a.NewError(a2a.ErrInvalidParams, "a file's url must be an http or https address")
			}
			link := store.Link{URL: string(content), Name: fileName(part.Filename)}
			if part.MediaType != "" {
				link.MediaType = mediaType(part.MediaType)
			}
			sent.links = append(sent.links, link)
		default:
			action, acts := acting(part)
			if !acts {
				return carried{}, a2a.NewError(a2a.ErrUnsupportedContentType, "a message that starts a task takes text, files and the action of a surface")
			}
			if sent.action != nil {
				return carried{}, a2a.NewError(a2a.ErrInvalidParams, "a message reports at most one action")
			}
			acted, err := actedOn(message, action)
			if err != nil {
				return carried{}, err
			}
			sent.action = &acted
			said, _ = action["userMessage"].(string)
		}
	}
	// A message of an action alone has what the button says as its text, or
	// else the action's name.
	if len(texts) == 0 && sent.action != nil {
		if said == "" {
			said = sent.action.Name
		}
		texts = []string{said}
	}
	sent.text = strings.Join(texts, "\n\n")
	size, most := h.driver.AttachmentLimits()
	switch {
	case sent.text == "" && len(sent.files) == 0 && len(sent.links) == 0:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, "message.parts must have text or a file")
	case len(sent.text) > maxBodyBytes:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("the text of a message has at most %d bytes", maxBodyBytes))
	case len(sent.files) > 0 && most == 0:
		return carried{}, coded(a2a.ErrUnsupportedContentType, "the installation takes no files in messages", errNoAttachments.Code)
	case len(sent.files) > most:
		return carried{}, coded(a2a.ErrInvalidParams, fmt.Sprintf("a message carries at most %d files", most), "too_many_attachments")
	case len(sent.links) > maxLinks:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("a message names at most %d files elsewhere", maxLinks))
	case sent.action != nil && message.ContextID == "":
		// The message starts a session, which has no surfaces yet.
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, "a message with an action continues the context of the action's surface")
	}
	for _, file := range sent.files {
		switch {
		case int64(len(file.content)) > size:
			return carried{}, coded(a2a.ErrInvalidParams, fmt.Sprintf("a file of a message has at most %d bytes", size), errAttachmentTooLarge.Code)
		case file.attachment != uuid.Nil && message.ContextID == "":
			// The message starts a session, which has no attachments yet.
			return carried{}, errUnattached
		}
	}
	return sent, nil
}

// errUnattached is the error for a message that names an attachment which
// its session does not have, names one twice, or names one that another
// message carries.
var errUnattached = coded(a2a.ErrInvalidParams, "a file's url names an attachment that the context does not have, or that a message carries already", "unknown_attachment")

// attach keeps the files that the message has in it as attachments of the
// session, and returns the IDs of the message's attachments in order.
func (h a2aHandler) attach(ctx context.Context, session store.Session, files []file) ([]uuid.UUID, error) {
	var attachments []uuid.UUID
	for _, file := range files {
		if file.attachment == uuid.Nil {
			kept, err := h.driver.Attach(ctx, session.ID, callerIn(ctx).id, file.name, file.mediaType, int64(len(file.content)), bytes.NewReader(file.content))
			switch {
			case errors.Is(err, objects.ErrFull):
				return nil, coded(a2a.ErrServerError, "the storage of files is full", errStorageFull.Code)
			case errors.Is(err, driver.ErrNoAttachments), errors.Is(err, driver.ErrAttachmentTooLarge):
				// The limits changed since the message was read.
				return nil, a2a.NewError(a2a.ErrInvalidParams, err.Error())
			case err != nil:
				return nil, refused(err)
			}
			file.attachment = kept.ID
		}
		attachments = append(attachments, file.attachment)
	}
	return attachments, nil
}

// actedOn returns the action that a message reports with an A2UI message: a
// button's action on a surface of the task that the message refers to, with
// the surface's data as the message's metadata has it. What it names is not
// checked.
func actedOn(message *a2a.Message, action map[string]any) (acted, error) {
	if len(message.ReferenceTasks) != 1 {
		return acted{}, a2a.NewError(a2a.ErrInvalidParams, "a message with an action refers to the task of the action's surface alone, in referenceTaskIds")
	}
	// A task that cannot be a turn is refused as one that is not the
	// session's.
	turn, _ := uuid.Parse(string(message.ReferenceTasks[0]))
	reported := acted{Turn: turn}
	reported.Surface, _ = action["surfaceId"].(string)
	reported.Name, _ = action["name"].(string)
	var err error
	if context, given := action["context"]; given {
		if reported.Context, err = json.Marshal(context); err != nil {
			return acted{}, err
		}
	}
	model, _ := message.Metadata[a2uiData].(map[string]any)
	surfaces, _ := model["surfaces"].(map[string]any)
	if data, changed := surfaces[reported.Surface].(map[string]any); changed {
		if reported.Data, err = json.Marshal(data); err != nil {
			return acted{}, err
		}
	}
	return reported, nil
}

// acted is a button's action on a surface of one of the session's ended
// turns, carried by a message.
type acted struct {
	Turn    uuid.UUID       `json:"turn"`
	Surface string          `json:"surface"`
	Name    string          `json:"name"`
	Context json.RawMessage `json:"context,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`
}

// actionOf checks the action that a message reports and returns it as the
// turn stores it. It returns an A2A error for an action that the agents do
// not take.
func (h a2aHandler) actionOf(ctx context.Context, sessionID uuid.UUID, action acted) (json.RawMessage, error) {
	switch {
	case action.Surface == "":
		return nil, a2a.NewError(a2a.ErrInvalidParams, "the action of a message names its surface, in surfaceId")
	case action.Name == "":
		return nil, a2a.NewError(a2a.ErrInvalidParams, "the action of a message has a name")
	case !object(action.Context) || !object(action.Data):
		return nil, a2a.NewError(a2a.ErrInvalidParams, "the context of an action and the data of its surface are objects")
	}
	drew, err := h.store.Turn(ctx, action.Turn)
	if errors.Is(err, store.ErrNotFound) || err == nil && (drew.SessionID != sessionID || drew.EndedAt == nil) {
		return nil, a2a.NewError(a2a.ErrInvalidParams, "a message with an action refers to an ended task of its context, in referenceTaskIds")
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(action)
}

// sentIn returns the parts of the turn's message as a task tells them: its
// text, the attachments that it carries, each by the address at which the
// API at the address serves it, the files elsewhere that it names, and the
// action that it reports, as an A2UI message.
func sentIn(turn store.Turn, attachments []store.Attachment, address string) a2a.ContentParts {
	var parts a2a.ContentParts
	if turn.Text != "" {
		parts = append(parts, a2a.NewTextPart(turn.Text))
	}
	for _, attachment := range attachments {
		part := a2a.NewFileURLPart(a2a.URL(attachmentsAt(address)+attachment.ID.String()), attachment.MediaType)
		part.Filename = attachment.Name
		parts = append(parts, part)
	}
	for _, link := range turn.Links {
		part := a2a.NewFileURLPart(a2a.URL(link.URL), link.MediaType)
		part.Filename = link.Name
		parts = append(parts, part)
	}
	var reported acted
	// The action is one of the Supervisor's own records.
	if turn.Action != nil && json.Unmarshal(turn.Action, &reported) == nil {
		parts = append(parts, actionPart(reported.Surface, pressed{Name: reported.Name, Context: reported.Context}))
	}
	return parts
}
