package maintenance

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"callcenter/internal/storage"
)

type fakeStore struct {
	objects []storage.Object
	removed []string
}

func (f *fakeStore) ListTenantObjects(_ context.Context, fn func(storage.Object) error) error {
	for _, o := range f.objects {
		if err := fn(o); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeStore) RemoveObjects(_ context.Context, keys []string) error {
	f.removed = append(f.removed, keys...)
	return nil
}

func TestReconcileFindsOnlyObjectsOfMissingTenants(t *testing.T) {
	live, gone := uuid.New(), uuid.New()
	store := &fakeStore{objects: []storage.Object{
		{Key: "tenants/" + live.String() + "/recordings/a.ogg", Size: 10},
		{Key: "tenants/" + gone.String() + "/recordings/b.ogg", Size: 20},
		{Key: "tenants/" + gone.String() + "/recordings/c.ogg", Size: 30},
		{Key: "tenants/not-a-uuid/x.ogg", Size: 5},
		{Key: "tenants/loose-file", Size: 1},
	}}
	exists := func(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]bool, error) {
		m := map[uuid.UUID]bool{}
		for _, id := range ids {
			m[id] = id == live
		}
		return m, nil
	}

	got, err := Reconcile(context.Background(), store, exists)
	if err != nil {
		t.Fatal(err)
	}
	if got.Scanned != 5 || len(got.Orphans) != 1 || got.Orphans[0].TenantID != gone || got.Orphans[0].Objects != 2 || got.Orphans[0].Bytes != 50 {
		t.Fatalf("unexpected reconciliation: %+v", got)
	}
	if len(got.Unrecognised) != 2 {
		t.Errorf("unrecognised = %v, want 2 keys", got.Unrecognised)
	}
	if len(store.removed) != 0 {
		t.Fatal("Reconcile must never delete")
	}

	n, err := DeleteOrphans(context.Background(), store, got.Orphans)
	if err != nil || n != 2 {
		t.Fatalf("DeleteOrphans = %d, %v", n, err)
	}
	for _, k := range store.removed {
		if id, _ := tenantOf(k); id != gone {
			t.Errorf("removed %s, which belongs to a live tenant or is unrecognised", k)
		}
	}
}
