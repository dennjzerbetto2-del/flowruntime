package configstore_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/configstore"
)

type openStore func(context.Context) (configstore.Store, error)

func TestSQLite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config #1.db")
	exerciseStore(t, func(ctx context.Context) (configstore.Store, error) {
		return configstore.OpenSQLite(ctx, path)
	})
}

func TestPostgres(t *testing.T) {
	dsn := os.Getenv("FLOWRUNTIME_TEST_CONFIG_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set FLOWRUNTIME_TEST_CONFIG_POSTGRES_DSN for a disposable database")
	}
	exerciseStore(t, func(ctx context.Context) (configstore.Store, error) {
		return configstore.OpenPostgres(ctx, dsn)
	})
}

func exerciseStore(t *testing.T, open openStore) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	first, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	key := fmt.Sprintf("config-store-test-%d", time.Now().UnixNano())
	bundle := func(content string) config.Bundle {
		return config.Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": content, "steps.star": "print(1)"}}
	}
	if _, err := first.Get(ctx, key); !errors.Is(err, configstore.ErrNotFound) {
		t.Fatalf("get missing: %v", err)
	}
	if _, err := first.Save(ctx, key, 1, bundle("existing")); !errors.Is(err, configstore.ErrNotFound) {
		t.Fatalf("save missing: %v", err)
	}
	if _, err := first.Activate(ctx, key, 1); !errors.Is(err, configstore.ErrNotFound) {
		t.Fatalf("activate missing: %v", err)
	}

	state, err := first.Init(ctx, key, bundle("seed"))
	if err != nil || state.Draft.Revision != 1 || state.Active.Revision != 1 {
		t.Fatalf("seed: %#v %v", state, err)
	}
	state, err = second.Init(ctx, key, bundle("should not overwrite"))
	if err != nil || state.Draft.Bundle.Files["flow.yaml"] != "seed" {
		t.Fatalf("duplicate init: %#v %v", state, err)
	}

	var wg sync.WaitGroup
	results := make(chan error, 2)
	for i, store := range []configstore.Store{first, second} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := store.Save(ctx, key, 1, bundle(fmt.Sprintf("winner %d", i)))
			results <- err
		}()
	}
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		switch {
		case err == nil:
			successes++
		case errors.Is(err, configstore.ErrConflict):
			conflicts++
		default:
			t.Fatalf("unexpected save error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("save results successes=%d conflicts=%d", successes, conflicts)
	}
	state, err = first.Get(ctx, key)
	if err != nil || state.Draft.Revision != 2 || state.Active.Revision != 1 || state.Active.Bundle.Files["flow.yaml"] != "seed" {
		t.Fatalf("draft save: %#v %v", state, err)
	}
	if _, err := first.Activate(ctx, key, 1); !errors.Is(err, configstore.ErrConflict) {
		t.Fatalf("activate stale: %v", err)
	}
	want := state.Draft.Bundle.Files["flow.yaml"]
	state, err = first.Activate(ctx, key, 2)
	if err != nil || state.Active.Revision != 2 || state.Active.Bundle.Files["flow.yaml"] != want {
		t.Fatalf("activate: %#v %v", state, err)
	}

	third, err := open(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()
	state, err = third.Get(ctx, key)
	if err != nil || state.Active.Revision != 2 || state.Active.Bundle.Root != "flow.yaml" || state.Active.Bundle.Files["steps.star"] != "print(1)" {
		t.Fatalf("reopened store: %#v %v", state, err)
	}
}

func TestSQLiteSaveActivateRace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "config.db")
	first, err := configstore.OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := configstore.OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()

	original := config.Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": "original"}}
	edited := config.Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": "edit"}}
	if _, err := first.Init(ctx, "race", original); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Save(ctx, "race", 1, edited); err != nil {
		t.Fatal(err)
	}

	start := make(chan struct{})
	activate := make(chan error, 1)
	save := make(chan error, 1)
	go func() { <-start; _, err := first.Activate(ctx, "race", 2); activate <- err }()
	go func() { <-start; _, err := second.Save(ctx, "race", 2, original); save <- err }()
	close(start)
	if err := <-save; err != nil {
		t.Fatalf("save: %v", err)
	}
	activationErr := <-activate
	state, err := first.Get(ctx, "race")
	if err != nil || state.Draft.Revision != 3 {
		t.Fatalf("read: %#v %v", state, err)
	}
	switch {
	case activationErr == nil:
		if state.Active.Revision != 2 || state.Active.Bundle.Files["flow.yaml"] != "edit" {
			t.Fatalf("wrong activated revision: %#v", state.Active)
		}
	case errors.Is(activationErr, configstore.ErrConflict):
		if state.Active.Revision != 1 || state.Active.Bundle.Files["flow.yaml"] != "original" {
			t.Fatalf("conflicting activation modified state: %#v", state.Active)
		}
	default:
		t.Fatalf("activate: %v", activationErr)
	}
}

func TestSQLiteFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mode check")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "config.db")
	store, err := configstore.OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0077 != 0 {
		t.Fatalf("configuration database is too permissive: %o", info.Mode().Perm())
	}
	if err := os.Chmod(path, 0640); err != nil {
		t.Fatal(err)
	}
	store, err = configstore.OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0640 {
		t.Fatalf("existing configuration database mode changed to %o", info.Mode().Perm())
	}
}
