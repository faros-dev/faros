package github

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

// Issues and pull requests are read through GraphQL: one request returns a
// page of pull requests with their labels, people, latest reviews and the
// state of their checks, where REST would take one request per pull request
// for the reviews alone.

// graphQLURL derives the GraphQL endpoint from the REST API URL:
// api.github.com/graphql, and <host>/api/graphql for GitHub Enterprise Server.
func graphQLURL(apiURL string) string {
	apiURL = strings.TrimRight(apiURL, "/")
	if strings.HasSuffix(apiURL, "/api/v3") {
		return strings.TrimSuffix(apiURL, "/v3") + "/graphql"
	}
	return apiURL + "/graphql"
}

type graphQLError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// graphql runs one query. GitHub answers most failures with 200 and a list of
// errors; those come back as an APIError like a REST failure would.
func (c *API) graphql(ctx context.Context, query string, vars map[string]any, out any) error {
	var resp struct {
		Data   json.RawMessage `json:"data"`
		Errors []graphQLError  `json:"errors"`
	}
	body := map[string]any{"query": query, "variables": vars}
	if err := do(ctx, http.MethodPost, graphQLURL(c.APIURL), "Bearer "+c.Token, body, &resp); err != nil {
		return err
	}
	if len(resp.Errors) > 0 {
		e := resp.Errors[0]
		apiErr := &APIError{Status: http.StatusBadRequest, Message: e.Message}
		switch e.Type {
		case "RATE_LIMITED":
			apiErr.Status, apiErr.RateLimited = http.StatusForbidden, true
		case "NOT_FOUND":
			apiErr.Status = http.StatusNotFound
		case "FORBIDDEN":
			apiErr.Status = http.StatusForbidden
		}
		return apiErr
	}
	return json.Unmarshal(resp.Data, out)
}

// ItemLabel is a label as read with an item.
type ItemLabel struct {
	Name  string
	Color string
}

// ItemReview is the latest review of one person.
type ItemReview struct {
	Login       string
	State       string
	SubmittedAt time.Time
}

// Item is an issue or a pull request. The fields after MergedAt are set for
// pull requests only.
type Item struct {
	Pull        bool
	Number      int
	Title       string
	URL         string
	State       string // OPEN, CLOSED or MERGED
	StateReason string
	Draft       bool
	Author      string
	Assignees   []string
	Labels      []ItemLabel
	Milestone   string
	Comments    int
	CreatedAt   time.Time
	UpdatedAt   time.Time
	ClosedAt    *time.Time
	MergedAt    *time.Time

	RequestedReviewers []string
	RequestedTeams     []string
	Reviews            []ItemReview
	ReviewDecision     string
	Checks             string
	Mergeable          string
	Additions          int
	Deletions          int
	HeadRef            string
	BaseRef            string
}

const itemFields = `
	number title url state createdAt updatedAt closedAt
	author { login }
	assignees(first: 20) { nodes { login } }
	labels(first: 40) { nodes { name color } }
	milestone { title }
	comments { totalCount }`

const issuesQuery = `query($owner: String!, $name: String!, $after: String, $states: [IssueState!], $since: DateTime) {
  repository(owner: $owner, name: $name) {
    issues(first: 100, after: $after, states: $states, filterBy: {since: $since}, orderBy: {field: UPDATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { ` + itemFields + ` stateReason }
    }
  }
}`

const pullsQuery = `query($owner: String!, $name: String!, $after: String, $states: [PullRequestState!]) {
  repository(owner: $owner, name: $name) {
    pullRequests(first: 50, after: $after, states: $states, orderBy: {field: UPDATED_AT, direction: DESC}) {
      pageInfo { hasNextPage endCursor }
      nodes { ` + itemFields + `
        isDraft mergedAt reviewDecision mergeable additions deletions headRefName baseRefName
        reviewRequests(first: 20) { nodes { requestedReviewer {
          __typename ... on User { login } ... on Bot { login } ... on Mannequin { login } ... on Team { slug } } } }
        latestReviews(first: 50) { nodes { author { login } state submittedAt } }
        latestOpinionatedReviews(first: 50) { nodes { author { login } state submittedAt } }
        commits(last: 1) { nodes { commit { statusCheckRollup { state } } } }
      }
    }
  }
}`

type gqlLogin struct {
	Login string `json:"login"`
}

type gqlReviews struct {
	Nodes []struct {
		Author      *gqlLogin `json:"author"`
		State       string    `json:"state"`
		SubmittedAt time.Time `json:"submittedAt"`
	} `json:"nodes"`
}

type gqlItem struct {
	Number      int        `json:"number"`
	Title       string     `json:"title"`
	URL         string     `json:"url"`
	State       string     `json:"state"`
	StateReason string     `json:"stateReason"`
	CreatedAt   time.Time  `json:"createdAt"`
	UpdatedAt   time.Time  `json:"updatedAt"`
	ClosedAt    *time.Time `json:"closedAt"`
	Author      *gqlLogin  `json:"author"`
	Assignees   struct {
		Nodes []gqlLogin `json:"nodes"`
	} `json:"assignees"`
	Labels struct {
		Nodes []struct {
			Name  string `json:"name"`
			Color string `json:"color"`
		} `json:"nodes"`
	} `json:"labels"`
	Milestone *struct {
		Title string `json:"title"`
	} `json:"milestone"`
	Comments struct {
		TotalCount int `json:"totalCount"`
	} `json:"comments"`

	IsDraft        bool       `json:"isDraft"`
	MergedAt       *time.Time `json:"mergedAt"`
	ReviewDecision *string    `json:"reviewDecision"`
	Mergeable      string     `json:"mergeable"`
	Additions      int        `json:"additions"`
	Deletions      int        `json:"deletions"`
	HeadRefName    string     `json:"headRefName"`
	BaseRefName    string     `json:"baseRefName"`
	ReviewRequests struct {
		Nodes []struct {
			RequestedReviewer *struct {
				Typename string `json:"__typename"`
				Login    string `json:"login"`
				Slug     string `json:"slug"`
			} `json:"requestedReviewer"`
		} `json:"nodes"`
	} `json:"reviewRequests"`
	LatestReviews            gqlReviews `json:"latestReviews"`
	LatestOpinionatedReviews gqlReviews `json:"latestOpinionatedReviews"`
	Commits                  struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string `json:"state"`
				} `json:"statusCheckRollup"`
			} `json:"commit"`
		} `json:"nodes"`
	} `json:"commits"`
}

type gqlPage struct {
	PageInfo struct {
		HasNextPage bool   `json:"hasNextPage"`
		EndCursor   string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []gqlItem `json:"nodes"`
}

func (g *gqlItem) item(pull bool) Item {
	it := Item{
		Pull: pull, Number: g.Number, Title: g.Title, URL: g.URL, State: g.State, StateReason: g.StateReason,
		CreatedAt: g.CreatedAt, UpdatedAt: g.UpdatedAt, ClosedAt: g.ClosedAt, Comments: g.Comments.TotalCount,
	}
	if g.Author != nil {
		it.Author = g.Author.Login
	}
	for _, a := range g.Assignees.Nodes {
		it.Assignees = append(it.Assignees, a.Login)
	}
	for _, l := range g.Labels.Nodes {
		it.Labels = append(it.Labels, ItemLabel{Name: l.Name, Color: l.Color})
	}
	if g.Milestone != nil {
		it.Milestone = g.Milestone.Title
	}
	if !pull {
		return it
	}
	it.Draft, it.MergedAt, it.Mergeable = g.IsDraft, g.MergedAt, g.Mergeable
	it.Additions, it.Deletions, it.HeadRef, it.BaseRef = g.Additions, g.Deletions, g.HeadRefName, g.BaseRefName
	if g.ReviewDecision != nil {
		it.ReviewDecision = *g.ReviewDecision
	}
	for _, n := range g.ReviewRequests.Nodes {
		switch r := n.RequestedReviewer; {
		case r == nil:
		case r.Typename == "Team":
			it.RequestedTeams = append(it.RequestedTeams, r.Slug)
		case r.Login != "":
			it.RequestedReviewers = append(it.RequestedReviewers, r.Login)
		}
	}
	it.Reviews = latestReviews(g.LatestReviews, g.LatestOpinionatedReviews)
	if n := g.Commits.Nodes; len(n) > 0 && n[0].Commit.StatusCheckRollup != nil {
		it.Checks = n[0].Commit.StatusCheckRollup.State
	}
	return it
}

// latestReviews keeps one review per person. An approval or a request for
// changes outweighs a comment left after it, the way GitHub counts them.
func latestReviews(latest, opinionated gqlReviews) []ItemReview {
	byLogin := map[string]ItemReview{}
	var order []string
	add := func(r gqlReviews, override bool) {
		for _, n := range r.Nodes {
			if n.Author == nil || n.Author.Login == "" || n.State == "PENDING" || n.State == "DISMISSED" {
				continue
			}
			if _, seen := byLogin[n.Author.Login]; !seen {
				order = append(order, n.Author.Login)
			} else if !override {
				continue
			}
			byLogin[n.Author.Login] = ItemReview{Login: n.Author.Login, State: n.State, SubmittedAt: n.SubmittedAt}
		}
	}
	add(latest, false)
	add(opinionated, true)
	out := make([]ItemReview, 0, len(order))
	for _, l := range order {
		out = append(out, byLogin[l])
	}
	return out
}

// ItemList is what ListItems read.
type ItemList struct {
	Items []Item
	// Truncated says there were more than maxPages pages: the least recently
	// updated items were not read.
	Truncated bool
}

// ListItems reads the issues (pull false) or pull requests of a repository,
// most recently updated first. Open limits it to open ones. A non-zero since
// stops at the first item updated before it. At most maxPages pages are read.
func (c *API) ListItems(ctx context.Context, repo string, pull, open bool, since time.Time, maxPages int) (*ItemList, error) {
	owner, name, _ := strings.Cut(repo, "/")
	vars := map[string]any{"owner": owner, "name": name}
	if open {
		vars["states"] = []string{"OPEN"}
	}
	query := pullsQuery
	if !pull {
		query = issuesQuery
		if !since.IsZero() {
			vars["since"] = since.UTC().Format(time.RFC3339)
		}
	}
	list := &ItemList{}
	for page := 0; ; page++ {
		if page == maxPages {
			list.Truncated = true
			return list, nil
		}
		var out struct {
			Repository *struct {
				Issues       *gqlPage `json:"issues"`
				PullRequests *gqlPage `json:"pullRequests"`
			} `json:"repository"`
		}
		if err := c.graphql(ctx, query, vars, &out); err != nil {
			return nil, err
		}
		if out.Repository == nil {
			return nil, &APIError{Status: http.StatusNotFound, Message: "repository not found"}
		}
		p := out.Repository.Issues
		if pull {
			p = out.Repository.PullRequests
		}
		if p == nil {
			return list, nil
		}
		for i := range p.Nodes {
			if !since.IsZero() && p.Nodes[i].UpdatedAt.Before(since) {
				return list, nil
			}
			list.Items = append(list.Items, p.Nodes[i].item(pull))
		}
		if !p.PageInfo.HasNextPage {
			return list, nil
		}
		vars["after"] = p.PageInfo.EndCursor
	}
}
