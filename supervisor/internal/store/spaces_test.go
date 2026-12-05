package store_test

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"aviary/supervisor/internal/store"
)

// The default space holds what is registered without a space, and the list
// of a space holds only what is in it.
func TestSpaces(t *testing.T) {
	t.Parallel()
	st := open(t)
	spaces, err := st.Spaces(ctx)
	if err != nil || len(spaces) != 1 || spaces[0].ID != store.DefaultSpace || spaces[0].Name != "default" || spaces[0].Atespace != "" {
		t.Errorf("Spaces = %+v, %v, want only the default space, in the installation's atespace", spaces, err)
	}
	if named, err := st.SpaceNamed(ctx, "default"); err != nil || named.ID != store.DefaultSpace {
		t.Errorf("SpaceNamed(default) = %+v, %v", named, err)
	}
	if _, err := st.SpaceNamed(ctx, "nowhere"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("SpaceNamed(nowhere): %v, want ErrNotFound", err)
	}
	provider, err := st.CreateProvider(ctx, store.Provider{Name: "models", URL: "https://models.example.com/v1"})
	if err != nil || provider.Space != store.DefaultSpace {
		t.Fatalf("CreateProvider = %+v, %v, want it in the default space", provider, err)
	}
	if listed, err := st.Providers(ctx, store.DefaultSpace); err != nil || len(listed) != 1 || listed[0].ID != provider.ID {
		t.Errorf("Providers of the default space = %+v, %v", listed, err)
	}
	if listed, err := st.Providers(ctx, uuid.New()); err != nil || len(listed) != 0 {
		t.Errorf("Providers of another space = %+v, %v, want none", listed, err)
	}
}
