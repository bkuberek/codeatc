package work

import (
	"context"
	"errors"

	"github.com/bkuberek/codeatc/internal/daemon/work/linear"
	"github.com/bkuberek/codeatc/internal/daemon/work/remote"
	"github.com/bkuberek/codeatc/internal/protocol"
)

type linearReader struct{ reader *linear.Reader }

func newLinearReader(read protocol.WorkRead, config protocol.TrackerConfig, env Env) (Reader, error) {
	client := &linear.Client{HTTP: env.HTTP, Now: env.Now, Key: func() (string, error) {
		credential, err := remote.ReadCredential(config.TokenFile, linear.Endpoint, protocol.TrackerLinear)
		if err != nil {
			return "", err
		}
		if credential.URL != linear.Endpoint {
			return "", &remote.Error{Code: "credential_refused"}
		}
		return credential.Token, nil
	}}
	reader, err := linear.New(client.Query, linear.Config{Team: read.Ref, Project: config.Project, Scope: config.Scope, Projects: config.Projects, AssignedToMe: config.AssignedToMe, StateMap: config.StateMap, Now: env.Now})
	if err != nil {
		return nil, readErr(protocol.CodeInvalid, "invalid Linear reader configuration")
	}
	return withHeads(AdaptAPIReader(&linearReader{reader: reader}), read), nil
}

func (r *linearReader) Snapshot(ctx context.Context) (protocol.WorkSnapshot, error) {
	frame, err := r.reader.Snapshot(ctx)
	if err != nil {
		return protocol.WorkSnapshot{}, linearReadError(err)
	}
	return frame, nil
}

func (r *linearReader) Item(ctx context.Context, id string) (protocol.WorkItem, error) {
	item, err := r.reader.Item(ctx, id)
	if err != nil {
		return protocol.WorkItem{}, linearReadError(err)
	}
	return item, nil
}

func linearReadError(err error) error {
	var re *remote.Error
	if errors.As(err, &re) {
		return readErr(re.Code, "Linear read failed: "+re.Code)
	}
	var le *linear.Error
	if errors.As(err, &le) {
		return readErr(le.Code, le.Error())
	}
	if errors.Is(err, linear.ErrNotFound) {
		return readErr(protocol.CodeNotFound, "the issue is not in the configured Linear team or project")
	}
	return readErr(protocol.WorkErrParseFailed, "invalid or incomplete Linear response")
}
