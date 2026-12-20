package client

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"

	v1 "aviary/api/v1"
)

// SignIn signs a person in to the client's identity provider, and keeps the
// token in file, with its refresh token next to it. With the provider's
// device authorization endpoint, it writes to out a page to open in a
// browser, on any device, and the code to enter there. Without one, it
// writes a page to open in a browser on this machine, which comes back to a
// port of 127.0.0.1. It returns once the person has signed in or refused.
func SignIn(ctx context.Context, client v1.AuthClient, file string, out io.Writer) error {
	provider, err := oidc.NewProvider(ctx, client.Issuer)
	if err != nil {
		return fmt.Errorf("find the identity provider %s: %w", client.Issuer, err)
	}
	endpoint := provider.Endpoint()
	endpoint.AuthStyle = oauth2.AuthStyleInParams
	config := &oauth2.Config{ClientID: client.ClientID, Endpoint: endpoint, Scopes: client.Scopes}
	var token *oauth2.Token
	if endpoint.DeviceAuthURL != "" {
		token, err = onDevice(ctx, config, out)
	} else {
		token, err = inBrowser(ctx, config, out)
	}
	if err != nil {
		return err
	}
	return saveToken(file, token, client.ClientID, endpoint.TokenURL)
}

// onDevice signs in with the device authorization grant.
func onDevice(ctx context.Context, config *oauth2.Config, out io.Writer) (*oauth2.Token, error) {
	device, err := config.DeviceAuth(ctx)
	if err != nil {
		return nil, fmt.Errorf("ask the identity provider for a code: %w", err)
	}
	if device.VerificationURIComplete != "" {
		fmt.Fprintf(out, "To sign in, open this page in a browser, and check that it shows the code %s:\n\n  %s\n\n",
			device.UserCode, device.VerificationURIComplete)
	} else {
		fmt.Fprintf(out, "To sign in, open this page in a browser, and enter the code %s:\n\n  %s\n\n",
			device.UserCode, device.VerificationURI)
	}
	token, err := config.DeviceAccessToken(ctx, device)
	if err != nil {
		return nil, fmt.Errorf("sign in: %w", err)
	}
	return token, nil
}

// signInWait is how long the sign-in in a browser may take.
const signInWait = 10 * time.Minute

// inBrowser signs in with the authorization code flow and PKCE. The browser
// comes back to a port of 127.0.0.1 with the code.
func inBrowser(ctx context.Context, config *oauth2.Config, out io.Writer) (*oauth2.Token, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	config.RedirectURL = "http://" + listener.Addr().String() + "/"
	state, verifier := rand.Text(), oauth2.GenerateVerifier()
	type answer struct {
		code string
		err  error
	}
	answers := make(chan answer, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		if query.Get("state") != state {
			http.Error(w, "This is not the sign-in that aviary waits for.", http.StatusBadRequest)
			return
		}
		got := answer{code: query.Get("code")}
		if failure := query.Get("error"); failure != "" || got.code == "" {
			got.err = fmt.Errorf("the identity provider refused to sign you in: %s %s", failure, query.Get("error_description"))
			http.Error(w, "The sign-in failed. aviary tells why.", http.StatusForbidden)
		} else {
			fmt.Fprintln(w, "Signed in. You can close this page.")
		}
		select {
		case answers <- got:
		default:
		}
	})}
	go server.Serve(listener)
	defer server.Close()
	fmt.Fprintf(out, "To sign in, open this page in a browser on this machine:\n\n  %s\n\n",
		config.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)))
	ctx, cancel := context.WithTimeout(ctx, signInWait)
	defer cancel()
	select {
	case got := <-answers:
		// The handler may still be flushing the browser's response.
		drain, stop := context.WithTimeout(ctx, time.Second)
		if err := server.Shutdown(drain); err != nil {
			server.Close()
		}
		stop()
		if got.err != nil {
			return nil, got.err
		}
		token, err := config.Exchange(ctx, got.code, oauth2.VerifierOption(verifier))
		if err != nil {
			return nil, fmt.Errorf("sign in: %w", err)
		}
		return token, nil
	case <-ctx.Done():
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, errors.New("no one signed in in time")
		}
		return nil, ctx.Err()
	}
}
