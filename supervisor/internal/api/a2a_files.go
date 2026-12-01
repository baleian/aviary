package api

import (
	"bytes"
	"context"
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

// carried is what a message that starts a task carries: its text and its
// files.
type carried struct {
	text string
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
// with a blank line between them, and its file parts. A file part has the
// file in it, or names it by its address: an attachment of the API by the
// address at which it is read, or a file elsewhere. It returns an A2A error
// for a message that carries what the agents do not take.
func (h a2aHandler) carriedBy(ctx context.Context, message *a2a.Message) (carried, error) {
	var sent carried
	var texts []string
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
			if id, ours := strings.CutPrefix(string(content), attachments); ours {
				attachment, err := uuid.Parse(id)
				if err != nil {
					return carried{}, a2a.NewError(a2a.ErrInvalidParams, "a file's url is not the address of an attachment")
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
			return carried{}, a2a.NewError(a2a.ErrUnsupportedContentType, "a message that starts a task takes text and files")
		}
	}
	sent.text = strings.Join(texts, "\n\n")
	size, most := h.driver.AttachmentLimits()
	switch {
	case sent.text == "" && len(sent.files) == 0 && len(sent.links) == 0:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, "message.parts must have text or a file")
	case len(sent.text) > maxBodyBytes:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("the text of a message has at most %d bytes", maxBodyBytes))
	case len(sent.files) > 0 && most == 0:
		return carried{}, a2a.NewError(a2a.ErrUnsupportedContentType, "the installation takes no files in messages")
	case len(sent.files) > most:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("a message carries at most %d files", most))
	case len(sent.links) > maxLinks:
		return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("a message names at most %d files elsewhere", maxLinks))
	}
	for _, file := range sent.files {
		switch {
		case int64(len(file.content)) > size:
			return carried{}, a2a.NewError(a2a.ErrInvalidParams, fmt.Sprintf("a file of a message has at most %d bytes", size))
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
var errUnattached = a2a.NewError(a2a.ErrInvalidParams, "a file's url names an attachment that the context does not have, or that a message carries already")

// attach keeps the files that the message has in it as attachments of the
// session, and returns the IDs of the message's attachments in order.
func (h a2aHandler) attach(ctx context.Context, session store.Session, files []file) ([]uuid.UUID, error) {
	var attachments []uuid.UUID
	for _, file := range files {
		if file.attachment == uuid.Nil {
			kept, err := h.driver.Attach(ctx, session.ID, callerIn(ctx).id, file.name, file.mediaType, int64(len(file.content)), bytes.NewReader(file.content))
			switch {
			case errors.Is(err, objects.ErrFull):
				return nil, a2a.NewError(a2a.ErrServerError, "the storage of files is full")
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

// sentIn returns the parts of the turn's message as a task tells them: its
// text, the attachments that it carries, each by the address at which the
// API at the address serves it, and the files elsewhere that it names.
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
	return parts
}
