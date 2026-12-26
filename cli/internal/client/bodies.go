package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	v1 "aviary/api/v1"
)

func turnPath(session, turn string) string {
	return "/v1/sessions/" + url.PathEscape(session) + "/turns/" + url.PathEscape(turn)
}

func (c *Client) Items(ctx context.Context, session, turn string, revision int64, after int) (v1.ItemPage, error) {
	path := fmt.Sprintf("%s/items?after=%d&revision=%d", turnPath(session, turn), after, revision)
	var page v1.ItemPage
	if err := c.do(ctx, http.MethodGet, path, nil, &page); err != nil {
		return v1.ItemPage{}, err
	}
	if page.Revision != revision || page.NextItem != 0 && (page.NextItem <= after || page.NextItem != after+len(page.Items)) {
		return v1.ItemPage{}, errors.New("turn changed while reading items")
	}
	return page, nil
}

// WriteBody streams a part of the text behind an excerpt. A partial download
// must never look like a successful read.
func (c *Client) WriteBody(ctx context.Context, session string, ref v1.Excerpt, start, end int64, out io.Writer) error {
	if start < 0 || start >= end || end > ref.End {
		return errors.New("invalid range of the text")
	}
	partial := start > 0 || end != ref.End
	within := ""
	if partial {
		within = fmt.Sprintf("bytes=%d-%d", start, end-1)
	}
	res, err := c.body(ctx, session, ref, url.Values{}, within)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if partial && (res.StatusCode != 206 || res.Header.Get("Content-Range") != fmt.Sprintf("bytes %d-%d/%d", start, end-1, ref.End)) || !partial && res.StatusCode != 200 || res.ContentLength >= 0 && res.ContentLength != end-start {
		return errors.New("unexpected range of the text")
	}
	hash := sha256.New()
	if !partial && ref.SHA256 != "" {
		out = io.MultiWriter(out, hash)
	}
	if _, err := io.CopyN(out, res.Body, end-start); err != nil {
		return err
	}
	if res.ContentLength < 0 {
		if n, err := io.CopyN(io.Discard, res.Body, 1); n != 0 || err != io.EOF {
			return errors.New("unexpected end of the text")
		}
	}
	if !partial && ref.SHA256 != "" && hex.EncodeToString(hash.Sum(nil)) != ref.SHA256 {
		return errors.New("the text has another checksum")
	}
	return nil
}

// WriteFile streams the bytes that the text behind an excerpt is the base64 of.
func (c *Client) WriteFile(ctx context.Context, session string, ref v1.Excerpt, out io.Writer) error {
	res, err := c.body(ctx, session, ref, url.Values{"decode": {"base64"}}, "")
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || res.ContentLength < 0 {
		return errors.New("unexpected answer for the file")
	}
	_, err = io.CopyN(out, res.Body, res.ContentLength)
	return err
}

func (c *Client) body(ctx context.Context, session string, ref v1.Excerpt, query url.Values, within string) (*http.Response, error) {
	query.Set("end", strconv.FormatInt(ref.End, 10))
	path := turnPath(session, ref.TurnID) + "/bodies/" + url.PathEscape(ref.ID) + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.address+path, nil)
	if err != nil {
		return nil, err
	}
	if within != "" {
		req.Header.Set("Range", within)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		defer res.Body.Close()
		var refusal v1.Error
		_ = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&refusal)
		return nil, &Error{Status: res.StatusCode, Code: refusal.Code, Message: refusal.Message}
	}
	return res, nil
}
