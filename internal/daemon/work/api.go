package work

import (
	"context"

	"github.com/bkuberek/codeatc/internal/protocol"
)

// APIReader lets API tracker subpackages use the shared wire item/snapshot model
// without importing this relay package or depending on its local parser metadata.
type APIReader interface {
	Snapshot(context.Context) (protocol.WorkSnapshot, error)
	Item(context.Context, string) (protocol.WorkItem, error)
}

type apiReader struct{ APIReader }

func (r apiReader) Snapshot(ctx context.Context) (snapshot, error) {
	frame, err := r.APIReader.Snapshot(ctx)
	if err != nil {
		return snapshot{}, err
	}
	return snapshot{items: frame.Items, dropped: frame.Dropped, droppedLowerBound: frame.DroppedLowerBound, states: frame.States}, nil
}

// AdaptAPIReader preserves API state options and truncation counts while applying
// the relay's common frame limits and optional local Git head augmentation.
func AdaptAPIReader(reader APIReader) Reader { return apiReader{reader} }
