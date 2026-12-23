package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/storage"
	"golang.org/x/sync/errgroup"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/iterator"
)

// listConcurrency bounds parallel object reads in ListGrants.
const listConcurrency = 8

// GCSStore is a GCS-based implementation of Store.
// Uses GCS object generation for optimistic locking.
type GCSStore struct {
	client *storage.Client
	bucket string
	prefix string
}

// NewGCSStore creates a new GCS-based store.
func NewGCSStore(ctx context.Context, bucket, prefix string) (*GCSStore, error) {
	client, err := storage.NewClient(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to create GCS client: %w", err)
	}

	return &GCSStore{
		client: client,
		bucket: bucket,
		prefix: prefix,
	}, nil
}

func (s *GCSStore) objectName(key string) string {
	if s.prefix != "" {
		return fmt.Sprintf("%s/%s.json", s.prefix, key)
	}
	return fmt.Sprintf("%s.json", key)
}

func (s *GCSStore) SaveGrantState(ctx context.Context, state *GrantState) error {
	key, err := state.Key()
	if err != nil {
		return fmt.Errorf("invalid grant state: %w", err)
	}

	if state.CreatedAt.IsZero() {
		state.CreatedAt = time.Now()
	}

	data, err := json.Marshal(state)
	if err != nil {
		return fmt.Errorf("failed to marshal state: %w", err)
	}

	obj := s.client.Bucket(s.bucket).Object(s.objectName(key))

	cond := storage.Conditions{DoesNotExist: state.Generation == 0, GenerationMatch: state.Generation}
	obj = obj.If(cond)
	w := obj.NewWriter(ctx)
	// Keep retries without reserving 16 MiB for every small state object.
	w.ChunkSize = min(w.ChunkSize, max(256<<10, len(data)+1))
	w.ContentType = "application/json"
	if state.Phase == Completed {
		w.Metadata = map[string]string{"phase": Completed}
	}
	if _, err := w.Write(data); err != nil {
		w.Close()
		if isPreConditionFailed(err) {
			return ErrConflict
		}
		return fmt.Errorf("write grant state: %w", err)
	}
	if err := w.Close(); err != nil {
		if isPreConditionFailed(err) {
			return ErrConflict
		}
		return fmt.Errorf("save grant state: %w", err)
	}
	state.Generation = w.Attrs().Generation
	return nil
}

func (s *GCSStore) GetGrantState(ctx context.Context, key string) (*GrantState, error) {
	obj := s.client.Bucket(s.bucket).Object(s.objectName(key))

	r, err := obj.NewReader(ctx)
	if err != nil {
		if errors.Is(err, storage.ErrObjectNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read state: %w", err)
	}
	defer r.Close()

	data, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("failed to read state data: %w", err)
	}

	var state GrantState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("failed to unmarshal state: %w", err)
	}

	if actual, err := state.Key(); err != nil || actual != key {
		return nil, fmt.Errorf("state key mismatch for %s", key)
	}
	state.Generation = r.Attrs.Generation
	return &state, nil
}

func (s *GCSStore) DeleteGrantState(ctx context.Context, key string, generation int64) error {
	obj := s.client.Bucket(s.bucket).Object(s.objectName(key))

	if generation <= 0 {
		return ErrConflict
	}
	if err := obj.If(storage.Conditions{GenerationMatch: generation}).Delete(ctx); err != nil {
		if isPreConditionFailed(err) {
			return ErrConflict
		}
		if errors.Is(err, storage.ErrObjectNotExist) {
			return nil
		}
		return fmt.Errorf("failed to delete state: %w", err)
	}

	return nil
}

func (s *GCSStore) recoveryGeneration(ctx context.Context) (int64, error) {
	attrs, err := s.client.Bucket(s.bucket).Object(s.objectName(".recovery")).Attrs(ctx)
	if errors.Is(err, storage.ErrObjectNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("check recovery: %w", err)
	}
	if time.Now().Before(attrs.Updated.Add(LeaseDuration)) {
		return 0, ErrConflict
	}
	return attrs.Generation, nil
}

func (s *GCSStore) CheckRecovery(ctx context.Context) error {
	_, err := s.recoveryGeneration(ctx)
	return err
}

func (s *GCSStore) LockRecovery(ctx context.Context) (func(context.Context) error, error) {
	gen, err := s.recoveryGeneration(ctx)
	if err != nil {
		return nil, err
	}
	obj := s.client.Bucket(s.bucket).Object(s.objectName(".recovery"))
	w := obj.If(storage.Conditions{DoesNotExist: gen == 0, GenerationMatch: gen}).NewWriter(ctx)
	w.ChunkSize = 0
	if err := w.Close(); err != nil {
		if isPreConditionFailed(err) {
			return nil, ErrConflict
		}
		return nil, fmt.Errorf("lock recovery: %w", err)
	}
	return func(ctx context.Context) error { return s.DeleteGrantState(ctx, ".recovery", w.Attrs().Generation) }, nil
}

func (s *GCSStore) ListGrants(ctx context.Context) ([]*GrantState, error) {
	prefix := s.prefix
	if prefix != "" {
		prefix += "/"
	}
	query := &storage.Query{Prefix: prefix}
	if err := query.SetAttrSelection([]string{"Name", "Metadata"}); err != nil {
		return nil, fmt.Errorf("select grant metadata: %w", err)
	}
	it := s.client.Bucket(s.bucket).Objects(ctx, query)
	var (
		mu      sync.Mutex
		grants  []*GrantState
		listErr error
		g       errgroup.Group
	)
	// A damaged object should not block reconciliation of other grants.
	g.SetLimit(listConcurrency)
	for ctx.Err() == nil {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			break
		}
		if err != nil {
			listErr = fmt.Errorf("failed to list objects: %w", err)
			break
		}
		if attrs.Metadata["phase"] == Completed || !strings.HasSuffix(attrs.Name, ".json") {
			continue
		}
		key := s.keyFromObjectName(attrs.Name)
		if !strings.HasPrefix(key, "projects/") && !strings.HasPrefix(key, "folders/") && !strings.HasPrefix(key, "organizations/") {
			continue
		}
		g.Go(func() error {
			state, err := s.GetGrantState(ctx, key)
			if err != nil {
				return fmt.Errorf("read grant %s: %w", key, err)
			}
			if state != nil && state.Phase != Completed {
				mu.Lock()
				grants = append(grants, state)
				mu.Unlock()
			}
			return nil
		})
	}
	err := g.Wait()
	return grants, errors.Join(listErr, err, ctx.Err())
}

func (s *GCSStore) keyFromObjectName(name string) string {
	name = strings.TrimPrefix(name, s.prefix+"/")
	name = strings.TrimSuffix(name, ".json")
	return name
}

func (s *GCSStore) Close() error {
	return s.client.Close()
}

func isPreConditionFailed(err error) bool {
	if err == nil {
		return false
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) && gerr.Code == http.StatusPreconditionFailed {
		return true
	}
	// Fallback for transports that don't surface a typed *googleapi.Error.
	return strings.Contains(err.Error(), "conditionNotMet") ||
		strings.Contains(err.Error(), "Precondition Failed")
}

var _ Store = (*GCSStore)(nil)
