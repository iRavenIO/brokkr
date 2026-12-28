package app

import (
	"context"
	"sync"
	"sync/atomic"

	"github.com/iRavenIO/odin/pkg/blob"
)

const objectStore = "odin.resource.object_store."

// objects is Brokkr's part of the object store that the settings name now. A changed setting is followed without a
// restart.
type objects struct {
	open func(ctx context.Context) (*blob.Store, error)

	// changed is set by a callback of the settings, which must not wait.
	changed atomic.Bool

	mu    sync.Mutex
	store *blob.Store
}

func (p *program) newObjects() *objects {
	o := &objects{open: p.openObjects}
	for _, name := range []string{"endpoint", "region", "bucket", "access_key", "secret_key", "path_style"} {
		p.settings.OnChange(objectStore+name, func() { o.changed.Store(true) })
	}
	return o
}

func (p *program) openObjects(ctx context.Context) (*blob.Store, error) {
	secret, err := p.settings.Secret(ctx, objectStore+"secret_key")
	if err != nil {
		return nil, err
	}
	defer clear(secret)
	return blob.Open(blob.Config{Endpoint: p.settings.Text(objectStore + "endpoint"), Region: p.settings.Text(objectStore + "region"),
		Bucket: p.settings.Text(objectStore + "bucket"), AccessKey: p.settings.Text(objectStore + "access_key"),
		SecretKey: string(secret), VirtualHost: !p.settings.Bool(objectStore + "path_style"), Tenant: p.tenant, Product: product})
}

func (o *objects) now(ctx context.Context) (*blob.Store, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.changed.Swap(false) {
		o.store = nil
	}
	if o.store == nil {
		s, err := o.open(ctx)
		if err != nil {
			return nil, err
		}
		o.store = s
	}
	return o.store, nil
}

// ping asks the store for a list under a name that nothing has. The key of the store needs the right to list.
func (o *objects) ping(ctx context.Context) error {
	s, err := o.now(ctx)
	if err != nil {
		return err
	}
	_, err = s.List(ctx, "readyz/", "")
	return err
}
