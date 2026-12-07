package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"

	"github.com/coder/websocket"

	v1 "aviary/api/v1"
)

// ExecProtocol is the protocol of the WebSocket of a command in a sandbox:
// Kubernetes' exec protocol.
const ExecProtocol = "v5.channel.k8s.io"

// Exec opens a command in the session's sandbox, as the query names it,
// and returns the WebSocket over which it runs, which the caller closes.
func (c *Client) Exec(ctx context.Context, session string, query url.Values) (*websocket.Conn, error) {
	address := c.address + "/v1/sessions/" + url.PathEscape(session) + "/exec?" + query.Encode()
	conn, answer, err := websocket.Dial(ctx, address, &websocket.DialOptions{
		HTTPClient: c.http, Subprotocols: []string{ExecProtocol},
	})
	if err != nil {
		if answer != nil && answer.StatusCode >= 300 {
			// The API's refusal says why.
			said, _ := io.ReadAll(answer.Body)
			var body v1.Error
			_ = json.Unmarshal(said, &body)
			return nil, &Error{Status: answer.StatusCode, Code: body.Code, Message: body.Message}
		}
		return nil, err
	}
	if conn.Subprotocol() != ExecProtocol {
		conn.CloseNow()
		return nil, errors.New("the API does not speak " + ExecProtocol)
	}
	// A message of the command's output is at most 32 KiB.
	conn.SetReadLimit(1 << 20)
	return conn, nil
}
