package work

import (
	"github.com/bkuberek/codeatc/internal/daemon/work/jira"
	"github.com/bkuberek/codeatc/internal/protocol"
)

func newJiraReader(read protocol.WorkRead, env Env) (Reader, error) {
	config, err := jira.ParseConfig(read.Ref, read.Config)
	if err != nil {
		return nil, readErr(protocol.CodeInvalid, "invalid Jira tracker configuration")
	}
	reader, err := jira.New(read.Ref, config, env.HTTP)
	if err != nil {
		return nil, readErr(protocol.CodeInvalid, "invalid Jira tracker configuration")
	}
	return withHeads(AdaptAPIReader(reader), read), nil
}
