// Package spaces makes an installation's spaces those that its Space
// resources declare: a space for each Space, with an atespace of its own,
// and nothing left of a space whose Space is gone.
package spaces

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
	"k8s.io/client-go/util/workqueue"

	"aviary/supervisor/internal/auth"
	"aviary/supervisor/internal/sandbox"
	"aviary/supervisor/internal/store"
)

// Resource is the resource that declares a space.
var Resource = schema.GroupVersionResource{Group: "aviary.io", Version: "v1alpha1", Resource: "spaces"}

// DefaultName is the name of the default space, which every installation
// has. A Space of that name does not create it, and deleting the Space does
// not delete it.
const DefaultName = "default"

// maxName limits the name of a space, which its atespace's name extends.
const maxName = 56

// Atespaces creates and deletes the atespaces of spaces. It is implemented
// by *sandbox.Client.
type Atespaces interface {
	CreateAtespace(ctx context.Context, atespace string) error
	DeleteAtespace(ctx context.Context, atespace string) error
}

// Agents stops the turns of a deleted space's agents and deletes the
// agents. It is implemented by *driver.Driver.
type Agents interface {
	Cancel(ctx context.Context, turn uuid.UUID) (store.Turn, error)
	DeleteAgent(ctx context.Context, id uuid.UUID) (store.Agent, error)
}

// Reconciler follows the Space resources of a namespace. Every Supervisor
// runs one: the database's constraints settle which Supervisor creates a
// space, and every step can be taken again.
type Reconciler struct {
	store     *store.Store
	atespaces Atespaces
	agents    Agents
	declared  dynamic.ResourceInterface
	informer  cache.SharedIndexInformer
	queue     workqueue.TypedRateLimitingInterface[string]
	namespace string
	// installation is the installation's atespace, which holds the sandboxes
	// of the default space.
	installation string
	// every is how often every space is looked at again, and what is left of
	// deleted spaces deleted.
	every time.Duration
}

// New returns the reconciler of the Spaces in the namespace. installation is
// the installation's atespace.
func New(st *store.Store, atespaces Atespaces, agents Agents, client dynamic.Interface, namespace, installation string, every time.Duration) *Reconciler {
	factory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, namespace, nil)
	r := &Reconciler{
		store: st, atespaces: atespaces, agents: agents,
		declared:  client.Resource(Resource).Namespace(namespace),
		informer:  factory.ForResource(Resource).Informer(),
		queue:     workqueue.NewTypedRateLimitingQueue(workqueue.DefaultTypedControllerRateLimiter[string]()),
		namespace: namespace, installation: installation, every: every,
	}
	_, _ = r.informer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    r.enqueue,
		UpdateFunc: func(_, changed any) { r.enqueue(changed) },
		DeleteFunc: r.enqueue,
	})
	return r
}

func (r *Reconciler) enqueue(object any) {
	key, err := cache.DeletionHandlingMetaNamespaceKeyFunc(object)
	if err != nil {
		return
	}
	if _, name, err := cache.SplitMetaNamespaceKey(key); err == nil {
		r.queue.Add(name)
	}
}

// Run follows the Spaces until ctx is done.
func (r *Reconciler) Run(ctx context.Context) {
	defer r.queue.ShutDown()
	go r.informer.Run(ctx.Done())
	if !cache.WaitForCacheSync(ctx.Done(), r.informer.HasSynced) {
		return
	}
	go r.work(ctx)
	ticker := time.NewTicker(r.every)
	defer ticker.Stop()
	for {
		r.lookAgain(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// lookAgain queues every declared space and every space in the store, which
// finds a space whose Space went while no Supervisor ran, and deletes what is
// left of deleted spaces.
func (r *Reconciler) lookAgain(ctx context.Context) {
	for _, key := range r.informer.GetStore().ListKeys() {
		if _, name, err := cache.SplitMetaNamespaceKey(key); err == nil {
			r.queue.Add(name)
		}
	}
	spaces, err := r.store.Spaces(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list spaces", "error", err)
		return
	}
	for _, space := range spaces {
		r.queue.Add(space.Name)
	}
	deleted, err := r.store.DeletedSpaces(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "list deleted spaces", "error", err)
		return
	}
	for _, space := range deleted {
		if err := r.empty(ctx, space); err != nil {
			slog.InfoContext(ctx, "deleting what is left of a space", "space", space.Name, "atespace", space.Atespace, "left", err)
		}
	}
}

func (r *Reconciler) work(ctx context.Context) {
	for {
		name, shutdown := r.queue.Get()
		if shutdown {
			return
		}
		if err := r.reconcile(ctx, name); err != nil {
			slog.WarnContext(ctx, "reconcile space", "space", name, "error", err)
			r.queue.AddRateLimited(name)
		} else {
			r.queue.Forget(name)
		}
		r.queue.Done(name)
	}
}

// Roles returns the rules of the roles in the named space, as its Space
// declares them in spec.editors and spec.members. A space without a Space
// has none. Each request reads them anew, so that a change applies within
// seconds.
func (r *Reconciler) Roles(name string) auth.Roles {
	object, exists, err := r.informer.GetStore().GetByKey(r.namespace + "/" + name)
	declared, _ := object.(*unstructured.Unstructured)
	if err != nil || !exists || declared == nil {
		return auth.Roles{}
	}
	spec, _, _ := unstructured.NestedMap(declared.Object, "spec")
	encoded, err := json.Marshal(spec)
	if err != nil {
		return auth.Roles{}
	}
	var roles auth.Roles
	if err := json.Unmarshal(encoded, &roles); err != nil {
		slog.Warn("read the roles of a space", "space", name, "error", err)
		return auth.Roles{}
	}
	return roles
}

// reconcile makes the named space match its Space: there while the Space is
// there, and deleted once it is not.
func (r *Reconciler) reconcile(ctx context.Context, name string) error {
	object, exists, err := r.informer.GetStore().GetByKey(r.namespace + "/" + name)
	if err != nil {
		return err
	}
	declared, _ := object.(*unstructured.Unstructured)
	if !exists || declared == nil || declared.GetDeletionTimestamp() != nil {
		return r.undeclare(ctx, name)
	}
	if name == DefaultName {
		return r.ready(ctx, declared, r.installation)
	}
	if len(name) > maxName || len(validation.IsDNS1123Label(name)) > 0 {
		return r.failed(ctx, declared, fmt.Errorf("the name must be a DNS label of at most %d characters", maxName))
	}
	space, err := r.store.SpaceNamed(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		space, err = r.create(ctx, name)
	}
	if err != nil {
		return r.failed(ctx, declared, err)
	}
	if err := r.atespaces.CreateAtespace(ctx, space.Atespace); err != nil {
		return r.failed(ctx, declared, err)
	}
	return r.ready(ctx, declared, space.Atespace)
}

// create creates the named space with an atespace of a name that no space
// has had: a space's atespace is never used again, since a request that
// Substrate authorized for an atespace that was deleted could act on a new
// one of the same name.
func (r *Reconciler) create(ctx context.Context, name string) (store.Space, error) {
	for range 5 {
		space, err := r.store.CreateSpace(ctx, name, name+"-"+suffix())
		if !errors.Is(err, store.ErrSpaceExists) {
			if err == nil {
				slog.InfoContext(ctx, "space created", "space", name, "atespace", space.Atespace)
			}
			return space, err
		}
		// Another Supervisor created the space, or an atespace had the name.
		if space, err := r.store.SpaceNamed(ctx, name); err == nil {
			return space, nil
		}
	}
	return store.Space{}, fmt.Errorf("no name found for the atespace of space %s", name)
}

// suffix returns six random lowercase letters and digits.
func suffix() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	random := make([]byte, 6)
	_, _ = rand.Read(random)
	for i, b := range random {
		random[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(random)
}

// undeclare deletes the named space, whose Space is gone. The default space
// stays.
func (r *Reconciler) undeclare(ctx context.Context, name string) error {
	if name == DefaultName {
		return nil
	}
	space, err := r.store.SpaceNamed(ctx, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := r.store.DeleteSpace(ctx, space.ID); err != nil {
		return err
	}
	slog.InfoContext(ctx, "space deleted", "space", name, "atespace", space.Atespace)
	if err := r.empty(ctx, space); err != nil {
		slog.InfoContext(ctx, "deleting what is left of a space", "space", name, "atespace", space.Atespace, "left", err)
	}
	return nil
}

// errLeft means that a deleted space still has something to delete, which a
// later look deletes.
var errLeft = errors.New("something is left")

// empty deletes what is left of a deleted space: it stops the turns of its
// agents and deletes the agents, which ends their sessions and deletes the
// sessions' sandboxes, then its model providers and MCP servers, and last
// its atespace. It returns errLeft until nothing is left.
func (r *Reconciler) empty(ctx context.Context, space store.Space) error {
	turns, err := r.store.UnfinishedTurnsOfSpace(ctx, space.ID)
	if err != nil {
		return err
	}
	for _, turn := range turns {
		if _, err := r.agents.Cancel(ctx, turn); err != nil && !errors.Is(err, store.ErrTurnEnded) && !errors.Is(err, store.ErrNotFound) {
			slog.WarnContext(ctx, "stop a turn of a deleted space", "space", space.Name, "turn", turn, "error", err)
		}
	}
	left := false
	agents, err := r.store.Agents(ctx, space.ID)
	if err != nil {
		return err
	}
	for _, agent := range agents {
		_, err := r.agents.DeleteAgent(ctx, agent.ID)
		switch {
		case errors.Is(err, store.ErrSessionBusy):
			left = true
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	servers, err := r.store.McpServers(ctx, space.ID)
	if err != nil {
		return err
	}
	for _, server := range servers {
		if err := r.store.DeleteMcpServer(ctx, server.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	providers, err := r.store.Providers(ctx, space.ID)
	if err != nil {
		return err
	}
	for _, provider := range providers {
		err := r.store.DeleteProvider(ctx, provider.ID)
		switch {
		case errors.Is(err, store.ErrInUse):
			left = true
		case err != nil && !errors.Is(err, store.ErrNotFound):
			return err
		}
	}
	if sandboxes, err := r.store.SandboxesOfSpace(ctx, space.ID); err != nil {
		return err
	} else if left || sandboxes > 0 {
		return errLeft
	}
	if err := r.atespaces.DeleteAtespace(ctx, space.Atespace); errors.Is(err, sandbox.ErrNotEmpty) {
		return errLeft
	} else if err != nil {
		return err
	}
	if err := r.store.EmptySpace(ctx, space.ID); err != nil {
		return err
	}
	slog.InfoContext(ctx, "space emptied", "space", space.Name, "atespace", space.Atespace)
	return nil
}

// status is the status of a Space.
type status struct {
	Atespace   string             `json:"atespace,omitempty"`
	Conditions []metav1.Condition `json:"conditions"`
}

// ready records on the Space that its space is ready, in the atespace.
func (r *Reconciler) ready(ctx context.Context, declared *unstructured.Unstructured, atespace string) error {
	return r.report(ctx, declared, atespace, metav1.ConditionTrue, "Ready", "")
}

// failed records on the Space why its space is not ready, and returns the
// error.
func (r *Reconciler) failed(ctx context.Context, declared *unstructured.Unstructured, err error) error {
	atespace, _, _ := unstructured.NestedString(declared.Object, "status", "atespace")
	if reported := r.report(ctx, declared, atespace, metav1.ConditionFalse, "Failed", err.Error()); reported != nil {
		slog.WarnContext(ctx, "report the status of a space", "space", declared.GetName(), "error", reported)
	}
	return err
}

// report patches the Space's status, unless it already says the same.
func (r *Reconciler) report(ctx context.Context, declared *unstructured.Unstructured, atespace string, ready metav1.ConditionStatus, reason, message string) error {
	var current status
	if raw, found, _ := unstructured.NestedMap(declared.Object, "status"); found {
		if encoded, err := json.Marshal(raw); err == nil {
			_ = json.Unmarshal(encoded, &current)
		}
	}
	condition := metav1.Condition{
		Type: "Ready", Status: ready, Reason: reason, Message: message,
		ObservedGeneration: declared.GetGeneration(), LastTransitionTime: metav1.Now(),
	}
	for _, had := range current.Conditions {
		if had.Type != "Ready" {
			continue
		}
		if had.Status == ready && had.Reason == reason && had.Message == message && had.ObservedGeneration == condition.ObservedGeneration && current.Atespace == atespace {
			return nil
		}
		if had.Status == ready {
			condition.LastTransitionTime = had.LastTransitionTime
		}
	}
	patch, err := json.Marshal(map[string]any{"status": status{Atespace: atespace, Conditions: []metav1.Condition{condition}}})
	if err != nil {
		return err
	}
	_, err = r.declared.Patch(ctx, declared.GetName(), types.MergePatchType, patch, metav1.PatchOptions{}, "status")
	if apierrors.IsNotFound(err) {
		return nil
	}
	return err
}
