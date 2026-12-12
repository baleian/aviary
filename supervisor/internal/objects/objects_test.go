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
	put(t, store, "files/f1", "the file")
	if keys := server.Keys("aviary", ""); !slices.Equal(keys, []string{"in/stallation/files/f1"}) {
		t.Errorf("keys = %v, want the key under the prefix of the location", keys)
	}
	object, err := store.Read(context.Background(), "files/f1", "")
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	read, err := io.ReadAll(object.Body)
	if err != nil || string(read) != "the file" || object.Size != int64(len("the file")) {
		t.Errorf("read = %q of %d bytes, %v; want the file", read, object.Size, err)
	}
	if _, err := store.Read(context.Background(), "files/none", ""); !errors.Is(err, objects.ErrNotFound) {
		t.Errorf("read of a key without an object = %v, want ErrNotFound", err)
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
	if _, err := store.Read(context.Background(), "a", ""); err == nil || errors.Is(err, objects.ErrNotFound) {
		t.Errorf("read from an unreachable store = %v, want an error other than ErrNotFound", err)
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

// A read takes a range as an HTTP Range header names it, and a delete takes
// the object away.
func TestRangesAndDeletes(t *testing.T) {
	t.Parallel()
	server := objectstest.New(t)
	store := server.Store(t, "s3://aviary/")
	put(t, store, "files/f1", "0123456789")
	for ranged, want := range map[string]struct{ body, at string }{
		"":           {"0123456789", ""},
		"bytes=2-4":  {"234", "bytes 2-4/10"},
		"bytes=7-":   {"789", "bytes 7-9/10"},
		"bytes=-2":   {"89", "bytes 8-9/10"},
		"bytes=8-99": {"89", "bytes 8-9/10"},
	} {
		part, err := store.Read(context.Background(), "files/f1", ranged)
		if err != nil {
			t.Fatalf("read %q: %v", ranged, err)
		}
		read, _ := io.ReadAll(part.Body)
		part.Body.Close()
		if string(read) != want.body || part.Size != int64(len(want.body)) || part.Range != want.at {
			t.Errorf("read %q = %q of %d bytes at %q, want %q at %q", ranged, read, part.Size, part.Range, want.body, want.at)
		}
	}
	if _, err := store.Read(context.Background(), "files/f1", "bytes=10-"); !errors.Is(err, objects.ErrRange) {
		t.Errorf("read past the end = %v, want ErrRange", err)
	}
	if err := store.Delete(context.Background(), "files/f1"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Read(context.Background(), "files/f1", ""); !errors.Is(err, objects.ErrNotFound) {
		t.Errorf("read after delete = %v, want ErrNotFound", err)
	}
	if err := store.Delete(context.Background(), "files/f1"); err != nil {
		t.Errorf("delete of a key without an object = %v, want no error", err)
	}
}

// A copy has the object's bytes under the prefix of the location, and stays
// when the object goes.
func TestCopies(t *testing.T) {
	t.Parallel()
	server := objectstest.New(t)
	store := server.Store(t, "s3://aviary/in/stallation")
	put(t, store, "files/f1", "the file")
	if err := store.Copy(context.Background(), "files/f1", "files/f2"); err != nil {
		t.Fatal(err)
	}
	if err := store.Delete(context.Background(), "files/f1"); err != nil {
		t.Fatal(err)
	}
	if copied, found := server.Object("aviary", "in/stallation/files/f2"); !found || string(copied) != "the file" {
		t.Errorf("copy = %q, %v; want the file", copied, found)
	}
	if err := store.Copy(context.Background(), "files/f1", "files/f3"); !errors.Is(err, objects.ErrNotFound) {
		t.Errorf("copy of a key without an object = %v, want ErrNotFound", err)
	}
}
