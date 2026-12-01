package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/a2aproject/a2a-go/v2/a2a"

	"aviary/supervisor/store"
)

// agentCard returns the A2A card of the request's agent. A deleted agent has
// none.
func (a *api) agentCard(w http.ResponseWriter, r *http.Request) error {
	agent := agentOf(r.Context())
	if agent.DeletedAt != nil {
		return errNotFound
	}
	card, err := json.Marshal(cardOf(agent, a.addressFor(r)))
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
// agent has one skill, itself.
func cardOf(agent store.Agent, api string) *a2a.AgentCard {
	name := agent.Name
	if name == "" {
		name = agent.Slug
	}
	description := agent.Description
	if description == "" {
		description = name
	}
	address := api + "/a2a/agents/" + agent.ID.String()
	return &a2a.AgentCard{
		Name:        name,
		Description: description,
		Version:     agent.UpdatedAt.UTC().Format(time.RFC3339),
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(address, a2a.TransportProtocolJSONRPC),
			a2a.NewAgentInterface(address, a2a.TransportProtocolHTTPJSON),
		},
		Capabilities:       a2aCapabilities,
		DefaultInputModes:  a2aInputs,
		DefaultOutputModes: a2aOutputs,
		Skills: []a2a.AgentSkill{
			{ID: agent.Slug, Name: name, Description: description, Tags: []string{agent.Slug}},
		},
	}
}
