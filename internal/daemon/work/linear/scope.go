package linear

import (
	"context"
	"errors"
	"slices"
)

const viewerQuery = `query CodeATCLinearViewer { viewer { id } }`
const projectsQuery = `query CodeATCLinearProjects($filter: ProjectFilter!, $first: Int!, $after: String) {
 projects(filter: $filter, first: $first, after: $after) { nodes { id name } pageInfo { hasNextPage endCursor } }
}`

// Resolve afresh for every read, including details. Never retain a membership grant
// across reads or share mutable scope state with a concurrent request.
func (r *Reader) resolveScope(ctx context.Context) (*Reader, error) {
	scoped := *r
	if r.config.Scope == "mine" || r.config.AssignedToMe {
		var data struct{ Viewer *struct{ ID string } }
		if err := r.query(ctx, viewerQuery, nil, &data); err != nil {
			return nil, err
		}
		if data.Viewer == nil || !ProjectPattern.MatchString(data.Viewer.ID) {
			return nil, errors.New("invalid Linear viewer response")
		}
		scoped.viewer = data.Viewer.ID
	}
	if r.config.Scope != "mine" && len(r.config.Projects) == 0 {
		return &scoped, nil
	}
	filter := map[string]any{"state": map[string]any{"nin": []string{"completed", "canceled"}}}
	if r.config.Scope == "mine" {
		user := map[string]any{"id": map[string]any{"eq": scoped.viewer}}
		filter["or"] = []any{map[string]any{"lead": user}, map[string]any{"members": map[string]any{"some": user}}}
	}
	if len(r.config.Projects) > 0 {
		filter["id"] = map[string]any{"in": r.config.Projects}
	}
	if r.config.Project != "" {
		filter["id"] = map[string]any{"eq": r.config.Project}
	}
	scoped.projects = map[string]string{}
	cursors := map[string]bool{}
	var after any
	for pages := 0; pages < 100; pages++ {
		var data struct {
			Projects *struct {
				Nodes    []struct{ ID, Name string }
				PageInfo pageInfo
			}
		}
		if err := r.query(ctx, projectsQuery, map[string]any{"filter": filter, "first": pageSize, "after": after}, &data); err != nil {
			return nil, err
		}
		if data.Projects == nil || len(data.Projects.Nodes) > pageSize {
			return nil, errors.New("invalid Linear projects response")
		}
		for _, p := range data.Projects.Nodes {
			if !ProjectPattern.MatchString(p.ID) {
				return nil, errors.New("invalid Linear project identifier")
			}
			if (len(r.config.Projects) > 0 && !slices.Contains(r.config.Projects, p.ID)) || (r.config.Project != "" && p.ID != r.config.Project) {
				return nil, errors.New("linear returned an out-of-scope project")
			}
			if _, exists := scoped.projects[p.ID]; exists {
				return nil, errors.New("duplicate Linear project")
			}
			if len(scoped.projects) == 100 {
				return nil, &Error{Code: "project_limit_exceeded"}
			}
			scoped.projects[p.ID] = line(p.Name, 128)
		}
		page := data.Projects.PageInfo
		if !page.HasNextPage {
			return &scoped, nil
		}
		if len(scoped.projects) == 100 {
			return nil, &Error{Code: "project_limit_exceeded"}
		}
		if page.EndCursor == "" || cursors[page.EndCursor] {
			return nil, errors.New("invalid or excessive Linear project pagination")
		}
		cursors[page.EndCursor] = true
		after = page.EndCursor
	}
	return nil, errors.New("linear project pagination exceeds read budget")
}
