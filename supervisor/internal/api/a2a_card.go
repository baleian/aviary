package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/store"
)

// agentCard returns the A2A card of the request's agent. A deleted agent has
// none.
func (a *api) agentCard(w http.ResponseWriter, r *http.Request) error {
	agent := agentOf(r.Context())
	if agent.DeletedAt != nil {
		return errNotFound
	}
	var issuers []auth.Issuer
	if a.callers.People != nil {
		issuers = a.callers.People.Issuers()
	}
	card, err := json.Marshal(cardOf(agent, a.addressFor(r), issuers))
	if err != nil {
		return err
	}
	sum := sha256.Sum256(card)
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
	// Answers a request that has the card already with 304.
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(card))
	return nil
}

// addressFor returns the address of the API: the one that the installation
// names, or else the one at which the request reached it.
func (a *api) addressFor(r *http.Request) string {
	if _, fromSandbox := callingSession(r.Context()); fromSandbox {
		return a.driver.SandboxAPI()
	}
	if a.address != "" {
		return a.address
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// cardOf returns the agent's A2A card, for an API at the address api. The
// agent has one skill, itself. Where callers sign in, the card names the
// issuers, of which a caller needs a token of one. The card of an agent that
// draws surfaces declares the A2A extension of A2UI.
func cardOf(agent store.Agent, api string, issuers []auth.Issuer) *a2a.AgentCard {
	description := agent.Description
	if description == "" {
		description = agent.Name
	}
	address := api + "/a2a/agents/" + agent.ID.String()
	var schemes a2a.NamedSecuritySchemes
	var requirements a2a.SecurityRequirementsOptions
	for i, issuer := range issuers {
		if schemes == nil {
			schemes = a2a.NamedSecuritySchemes{}
		}
		name := a2a.SecuritySchemeName(fmt.Sprintf("issuer-%d", i+1))
		schemes[name] = a2a.OpenIDConnectSecurityScheme{
			OpenIDConnectURL: strings.TrimSuffix(issuer.URL, "/") + "/.well-known/openid-configuration",
		}
		requirements = append(requirements, a2a.SecurityRequirements{name: a2a.SecuritySchemeScopes{}})
	}
	capabilities := a2aCapabilities
	if agent.A2UI {
		capabilities.Extensions = append(slices.Clone(capabilities.Extensions), a2uiSupport)
	}
	return &a2a.AgentCard{
		Name:        agent.Name,
		Description: description,
		Version:     agent.UpdatedAt.UTC().Format(time.RFC3339),
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(address, a2a.TransportProtocolJSONRPC),
			a2a.NewAgentInterface(address, a2a.TransportProtocolHTTPJSON),
		},
		Capabilities:       capabilities,
		DefaultInputModes:  a2aModes,
		DefaultOutputModes: a2aModes,
		Skills: []a2a.AgentSkill{
			{ID: agent.ID.String(), Name: agent.Name, Description: description, Tags: []string{}, Examples: agent.Examples},
		},
		SecuritySchemes:      schemes,
		SecurityRequirements: requirements,
	}
}
