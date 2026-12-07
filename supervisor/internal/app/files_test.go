package app

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	v1 "aviary/api/v1"
	"aviary/supervisor/internal/driver"
)

// upload uploads the body as a file for a message to the agent, and returns
// the response's status and the file. size, if not negative, is the length
// that the request gives.
func (s *supervisor) upload(agent, name, kind string, body io.Reader, size int64) (int, v1.File) {
	s.t.Helper()
	request, err := http.NewRequest("POST", s.api+"/v1/agents/"+agent+"/files?name="+name, body)
	if err != nil {
		s.t.Fatal(err)
	}
	request.ContentLength = size
	request.Header.Set("Content-Type", kind)
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	var file v1.File
	_ = json.NewDecoder(response.Body).Decode(&file)
	return response.StatusCode, file
}

// download reads the file at its URL, with the Range header if ranged is not
// empty, and returns the response and its body.
func (s *supervisor) download(address, ranged string) (*http.Response, string) {
	s.t.Helper()
	request, err := http.NewRequest("GET", address, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	if ranged != "" {
		request.Header.Set("Range", ranged)
	}
	response, err := httpClient.Do(request)
	if err != nil {
		s.t.Fatal(err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(response.Body)
	return response, string(body)
}

// naming returns a message in the context, or in a new one if contextID is
// empty, with the text and a part that names the file by its URL.
func naming(contextID, text, address string) *a2a.Message {
	message := saying(contextID, text)
	message.Parts = append(message.Parts, &a2a.Part{Content: a2a.URL(address)})
	return message
}

// A client uploads a file for a message to the agent, and reads it back as a
// download. A message that names the file has it written into the sandbox of
// its turn, which the harness gets a link to. The first message that names a
// file takes it for its session.
func TestAFileThatAMessageNames(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	agent := s.agent()
	status, file := s.upload(agent, "../notes.txt", "text/plain; charset=utf-8", strings.NewReader("to do"), 5)
	if status != http.StatusCreated || file.Name != "notes.txt" || file.MediaType != "text/plain" || file.Size != 5 ||
		file.URL != s.api+driver.FilePath+file.ID {
		t.Fatalf("upload = %d, %+v", status, file)
	}
	read, body := s.download(file.URL, "")
	if read.StatusCode != http.StatusOK || body != "to do" || read.Header.Get("Content-Type") != "text/plain" ||
		read.Header.Get("Content-Disposition") != `attachment; filename=notes.txt` ||
		read.Header.Get("X-Content-Type-Options") != "nosniff" || read.Header.Get("Content-Security-Policy") != "sandbox" {
		t.Errorf("download = %d %q, %v", read.StatusCode, body, read.Header)
	}
	if part, body := s.download(file.URL, "bytes=1-2"); part.StatusCode != http.StatusPartialContent || body != "o " ||
		part.Header.Get("Content-Range") != "bytes 1-2/5" {
		t.Errorf("download of bytes 1-2 = %d %q, %v", part.StatusCode, body, part.Header)
	}
	if past, _ := s.download(file.URL, "bytes=9-"); past.StatusCode != http.StatusRequestedRangeNotSatisfiable ||
		past.Header.Get("Content-Range") != "bytes */5" {
		t.Errorf("download past the end = %d, %v", past.StatusCode, past.Header)
	}

	remote := s.remote(agent, a2a.TransportProtocolHTTPJSON)
	sent := tell(t, remote, naming("", "read the file", file.URL))
	given := s.service.TurnWith(t, string(sent.ID))
	if written, found := s.service.File(given.Sandbox, "1/notes.txt"); !found || string(written) != "to do" {
		t.Errorf("the sandbox has %q, %v at 1/notes.txt, want the file", written, found)
	}
	var link struct{ Type, URI, Name, MimeType string }
	if len(given.Prompt) != 2 || json.Unmarshal(given.Prompt[1], &link) != nil || link.Type != "resource_link" ||
		link.URI != "file:///home/.attachments/1/notes.txt" || link.Name != "notes.txt" || link.MimeType != "" {
		t.Errorf("the prompt = %s, want the text and a link to the file without its type", given.Prompt)
	}
	given.Tell("started", started)
	given.Tell("finished", map[string]any{"stop_reason": "end_turn"})
	eventually(t, "the turn is recorded", func() bool { return s.recorded(sent.ID) })
	var listed v1.Turns
	s.request("GET", "/v1/sessions/"+sent.ContextID+"/turns", "", &listed)
	var message a2a.Message
	if len(listed.Turns) != 1 || json.Unmarshal(listed.Turns[0].Message, &message) != nil || len(message.Parts) != 2 ||
		message.Parts[1].Content != a2a.URL(file.URL) || message.Parts[1].Filename != "notes.txt" {
		t.Errorf("the turn's message = %s, want a part with the file's URL", listed.Turns[0].Message)
	}

	// Another session may not name the file, and the same session may name
	// it again, by the path of its URL alone.
	other := remote.SendMessage
	if _, err := other(t.Context(), &a2a.SendMessageRequest{Message: naming("", "and here", file.URL)}); err == nil ||
		!strings.Contains(err.Error(), "a part names a file that the message may not name") {
		t.Errorf("a message of another session that names the file: %v, want it refused", err)
	}
	again := tell(t, remote, naming(sent.ContextID, "read it again", driver.FilePath+file.ID))
	if written, found := s.service.File(s.service.TurnWith(t, string(again.ID)).Sandbox, "2/notes.txt"); !found || string(written) != "to do" {
		t.Errorf("the sandbox has %q, %v at 2/notes.txt, want the file again", written, found)
	}
}

// A file that a message carries in a part of its own is kept as a file,
// which the message then names by its URL, and the harness gets its bytes.
func TestAFileThatAMessageCarries(t *testing.T) {
	t.Parallel()
	s := install(t).supervisor()
	remote := s.remote(s.agent(), a2a.TransportProtocolHTTPJSON)
	picture := []byte("\x89PNG\r\n\x1a\n a picture")
	message := saying("", "what is this?")
	message.Parts = append(message.Parts, &a2a.Part{Content: a2a.Raw(picture), Filename: "a.png", MediaType: "image/png"})
	sent := tell(t, remote, message)
	given := s.service.TurnWith(t, string(sent.ID))
	var image struct{ Type, Data, MimeType string }
	if len(given.Prompt) != 2 || json.Unmarshal(given.Prompt[1], &image) != nil || image.Type != "image" ||
		image.Data != base64.StdEncoding.EncodeToString(picture) || image.MimeType != "image/png" {
		t.Errorf("the prompt = %s, want the text and the picture", given.Prompt)
	}
	read := task(t, remote, sent.ID)
	if len(read.History) == 0 || len(read.History[0].Parts) != 2 {
		t.Fatalf("the task's history = %+v", read.History)
	}
	part := read.History[0].Parts[1]
	address, isURL := part.Content.(a2a.URL)
	if !isURL || !strings.HasPrefix(string(address), s.api+driver.FilePath) || part.Filename != "a.png" || part.MediaType != "image/png" {
		t.Fatalf("the part of the picture in the task's history = %+v, want its URL", part)
	}
	if got, body := s.download(string(address), ""); got.StatusCode != http.StatusOK || body != string(picture) {
		t.Errorf("download of the picture = %d %q", got.StatusCode, body)
	}
}

// Files are refused without their length or above the limit, and a file that
// no message names is deleted after a while.
func TestTheLimitsOfFiles(t *testing.T) {
	t.Parallel()
	s := install(t, func(config *driver.Config) {
		config.MaxFileBytes = 8
		config.UnnamedFile = 300 * time.Millisecond
	}).supervisor()
	agent := s.agent()
	if status, _ := s.upload(agent, "a.txt", "text/plain", strings.NewReader("123456789"), 9); status != http.StatusRequestEntityTooLarge {
		t.Errorf("upload of a file above the limit = %d, want 413", status)
	}
	if status, _ := s.upload(agent, "a.txt", "text/plain", io.MultiReader(strings.NewReader("1")), -1); status != http.StatusLengthRequired {
		t.Errorf("upload without a length = %d, want 411", status)
	}
	if status, _ := s.upload(agent, "", "text/plain", strings.NewReader("1"), 1); status != http.StatusBadRequest {
		t.Errorf("upload without a name = %d, want 400", status)
	}
	status, file := s.upload(agent, "a.txt", "", strings.NewReader("1"), 1)
	if status != http.StatusCreated || file.MediaType != "application/octet-stream" {
		t.Fatalf("upload = %d, %+v", status, file)
	}
	eventually(t, "the file that no message names is deleted", func() bool {
		gone, _ := s.download(file.URL, "")
		return gone.StatusCode == http.StatusNotFound && len(s.objects.Keys("aviary", "spaces/")) == 0
	})
}
