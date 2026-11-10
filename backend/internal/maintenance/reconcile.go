package maintenance

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/google/uuid"

	"callcenter/internal/storage"
)

// Orphan is the recordings storage still holds for a tenant that no longer exists.
type Orphan struct {
	TenantID uuid.UUID
	Objects  int
	Bytes    int64
	keys     []string
}

// Reconciliation is the result of comparing the bucket with the tenants table.
type Reconciliation struct {
	Orphans []Orphan
	// Unrecognised keys do not look like tenants/<uuid>/...; they are reported, never deleted.
	Unrecognised []string
	Scanned      int
}

// TenantFilter answers which of the given tenants still exist.
type TenantFilter func(ctx context.Context, ids []uuid.UUID) (existing map[uuid.UUID]bool, err error)

// Reconcile lists the bucket and finds objects whose tenant is gone.
func Reconcile(ctx context.Context, store storage.Admin, exists TenantFilter) (Reconciliation, error) {
	byTenant := map[uuid.UUID]*Orphan{}
	var out Reconciliation
	err := store.ListTenantObjects(ctx, func(o storage.Object) error {
		out.Scanned++
		id, ok := tenantOf(o.Key)
		if !ok {
			out.Unrecognised = append(out.Unrecognised, o.Key)
			return nil
		}
		g := byTenant[id]
		if g == nil {
			g = &Orphan{TenantID: id}
			byTenant[id] = g
		}
		g.Objects++
		g.Bytes += o.Size
		g.keys = append(g.keys, o.Key)
		return nil
	})
	if err != nil {
		return Reconciliation{}, err
	}
	ids := make([]uuid.UUID, 0, len(byTenant))
	for id := range byTenant {
		ids = append(ids, id)
	}
	existing, err := exists(ctx, ids)
	if err != nil {
		return Reconciliation{}, fmt.Errorf("check tenants: %w", err)
	}
	for id, g := range byTenant {
		if !existing[id] {
			out.Orphans = append(out.Orphans, *g)
		}
	}
	sort.Slice(out.Orphans, func(i, j int) bool { return out.Orphans[i].TenantID.String() < out.Orphans[j].TenantID.String() })
	return out, nil
}

// DeleteOrphans removes the objects of every orphaned tenant and returns how many it removed.
func DeleteOrphans(ctx context.Context, store storage.Admin, orphans []Orphan) (int, error) {
	var keys []string
	for _, o := range orphans {
		keys = append(keys, o.keys...)
	}
	if len(keys) == 0 {
		return 0, nil
	}
	if err := store.RemoveObjects(ctx, keys); err != nil {
		return 0, err
	}
	return len(keys), nil
}

func tenantOf(key string) (uuid.UUID, bool) {
	rest, ok := strings.CutPrefix(key, "tenants/")
	if !ok {
		return uuid.Nil, false
	}
	idPart, _, ok := strings.Cut(rest, "/")
	if !ok {
		return uuid.Nil, false
	}
	id, err := uuid.Parse(idPart)
	return id, err == nil
}
