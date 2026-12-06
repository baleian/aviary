package objects_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"

	"aviary/supervisor/internal/objects"
	"aviary/supervisor/internal/objects/objectstest"
)

// put writes content as the object of key.
func put(t *testing.T, store *objects.Store, key, content string) {
	t.Helper()
	// Not a strings.Reader, which the client could read twice: the body of
	// an upload is read once.
	body := io.MultiReader(strings.NewReader(content))
	if err := store.Put(context.Background(), key, body, int64(len(content))); err != nil {
		t.Fatalf("put %s: %v", key, err)
	}
}

// An object is kept under the prefix of the location, and read back whole.
func TestObjectsAreKeptUnderTheLocation(t *testing.T) {
	t.Parallel()
	server := objectstest.New(t)
	store := server.Store(t, "s3://aviary/in/stallation")
	put(t, store, "turns/t1", "the turn")
	if keys := server.Keys("aviary", ""); !slices.Equal(keys, []string{"in/stallation/turns/t1"}) {
		t.Errorf("keys = %v, want the key under the prefix of the location", keys)
	}
	object, size, err := store.Get(context.Background(), "turns/t1")
	if err != nil {
		t.Fatal(err)
	}
	defer object.Close()
	read, err := io.ReadAll(object)
	if err != nil || string(read) != "the turn" || size != int64(len("the turn")) {
		t.Errorf("get = %q of %d bytes, %v; want the turn", read, size, err)
	}
	if _, _, err := store.Get(context.Background(), "turns/none"); !errors.Is(err, objects.ErrNotFound) {
		t.Errorf("get of a key without an object = %v, want ErrNotFound", err)
	}
	empty := server.Store(t, "s3://aviary/")
	put(t, empty, "top", "")
	if _, found := server.Object("aviary", "top"); !found {
		t.Errorf("an empty object at the root of the bucket is not kept: %v", server.Keys("aviary", ""))
	}
}

// A store that cannot be reached fails, and is not taken for one without the
// object.
func TestAnUnreachableStoreFails(t *testing.T) {
	t.Parallel()
	server := objectstest.New(t)
	store := server.Store(t, "s3://aviary/")
	server.Down(true)
	if err := store.Put(context.Background(), "a", strings.NewReader("a"), 1); err == nil {
		t.Error("put to an unreachable store succeeded")
	}
	if _, _, err := store.Get(context.Background(), "a"); err == nil || errors.Is(err, objects.ErrNotFound) {
		t.Errorf("get from an unreachable store = %v, want an error other than ErrNotFound", err)
	}
}

func TestLocations(t *testing.T) {
	t.Parallel()
	for _, location := range []string{"", "aviary", "gs://aviary/", "s3://", "s3:///prefix/", "s3://key:secret@aviary/", "s3://aviary/?a=b"} {
		if _, err := objects.New(aws.Config{Region: "us-east-1"}, location); err == nil {
			t.Errorf("location %q is taken, want it refused", location)
		}
	}
}
