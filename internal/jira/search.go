package jira

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"time"

	"github.com/sekogan/minime/internal/model"
)

const (
	searchPath     = "/rest/api/3/search/jql"
	searchFields   = "summary,issuetype,priority,status,created,creator,assignee,project,components,labels,parent"
	searchPageSize = 50
	pageTokenParam = "nextPageToken"
	assignedToUser = "assignee = currentUser()"
	// searchOrder keeps an issue on its page when somebody updates it
	// during the search.
	searchOrder = " ORDER BY created ASC"
	// timeLayout is the format of a time in Jira, for example
	// "2026-01-31T09:18:00.000+0100".
	timeLayout      = "2006-01-02T15:04:05.000Z0700"
	doneCategoryKey = "done"
)

// Issue is a ticket that a search found. The user of the client is its
// assignee.
type Issue struct {
	Ticket model.Ticket
	// IsCreatedByAssignee is false if Jira does not name the creator.
	IsCreatedByAssignee bool
	// IsDone is true if the status is in the category "done".
	IsDone     bool
	ProjectKey string
	// PriorityName is empty if the issue has no priority.
	PriorityName string
	StatusName   string
	Components   []string
	Labels       []string
	// ParentID is empty if the issue has no parent.
	ParentID model.TicketID
}

type searchPage struct {
	Issues        []issue `json:"issues"`
	IsLast        bool    `json:"isLast"`
	NextPageToken string  `json:"nextPageToken"`
}

// UpdatedSince returns the tickets that are assigned to the user and were
// updated at the given time or later. It can also return tickets with a
// slightly older update.
func (c *Client) UpdatedSince(ctx context.Context, since time.Time) ([]Issue, error) {
	issues, err := c.search(ctx, updatedSinceQuery(since, time.Now()))
	if err != nil {
		return nil, fmt.Errorf("search the updated tickets: %w", err)
	}
	return issues, nil
}

// updatedSinceQuery uses a time relative to now. Jira reads an absolute
// time in the time zone of the user profile, and the client does not know
// that zone. Jira takes only whole minutes. One more minute covers the
// time until Jira runs the query.
func updatedSinceQuery(since, now time.Time) string {
	minutes := max(int64(math.Ceil(now.Sub(since).Minutes())), 0) + 1
	return fmt.Sprintf(`%s AND updated >= "-%dm"`, assignedToUser, minutes)
}

// FindAssigned returns the ticket if it is assigned to the user. It
// returns false if the ticket has another assignee or none. A ticket that
// does not exist or that the user may not see is an error. A moved ticket
// can come back with its new ID.
func (c *Client) FindAssigned(ctx context.Context, id model.TicketID) (Issue, bool, error) {
	if !ticketIDPattern.MatchString(string(id)) {
		return Issue{}, false, fmt.Errorf("%w: %q", errBadTicketID, id)
	}
	issues, err := c.search(ctx, fmt.Sprintf(`key = "%s" AND %s`, id, assignedToUser))
	if err != nil {
		return Issue{}, false, fmt.Errorf("search %s: %w", id, err)
	}
	switch len(issues) {
	case 0:
		return Issue{}, false, nil
	case 1:
		return issues[0], true, nil
	default:
		return Issue{}, false, fmt.Errorf("search %s: %w: %d tickets", id, errBadResponse, len(issues))
	}
}

// search returns the issues of all pages. The query must limit the
// issues to those assigned to the user.
func (c *Client) search(ctx context.Context, jql string) ([]Issue, error) {
	token, err := c.readToken()
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"jql":        {jql + searchOrder},
		"fields":     {searchFields},
		"maxResults": {strconv.Itoa(searchPageSize)},
	}
	var issues []Issue
	for {
		page, err := c.fetchPage(ctx, token, query)
		if err != nil {
			return nil, err
		}
		for _, decoded := range page.Issues {
			found, err := issueFromResponse(decoded)
			if err != nil {
				return nil, err
			}
			issues = append(issues, found)
		}
		if page.IsLast {
			return issues, nil
		}
		if page.NextPageToken == "" || page.NextPageToken == query.Get(pageTokenParam) {
			return nil, fmt.Errorf("%w: no token for the next page", errBadResponse)
		}
		query.Set(pageTokenParam, page.NextPageToken)
	}
}

func (c *Client) fetchPage(ctx context.Context, token string, query url.Values) (searchPage, error) {
	response, err := c.get(ctx, token, searchPath, query)
	if err != nil {
		return searchPage{}, err
	}
	defer func() { _ = response.Body.Close() }()
	var page searchPage
	err = decodeResponse(response, &page)
	return page, err
}

func issueFromResponse(decoded issue) (Issue, error) {
	ticket, err := ticketFromIssue(decoded)
	if err != nil {
		return Issue{}, err
	}
	fields := decoded.Fields
	ticket.CreatedAt, err = time.Parse(timeLayout, fields.Created)
	if err != nil {
		return Issue{}, fmt.Errorf("%w: the creation time of %s: %w", errBadResponse, ticket.ID, err)
	}
	switch {
	case fields.Assignee.ID == "":
		return Issue{}, fmt.Errorf("%w: %s has no assignee", errBadResponse, ticket.ID)
	case fields.Status.Category.Key == "":
		return Issue{}, fmt.Errorf("%w: %s has no status category", errBadResponse, ticket.ID)
	}
	found := Issue{
		Ticket:              ticket,
		IsCreatedByAssignee: fields.Creator.ID == fields.Assignee.ID,
		IsDone:              fields.Status.Category.Key == doneCategoryKey,
		ProjectKey:          fields.Project.Key,
		PriorityName:        fields.Priority.Name,
		StatusName:          fields.Status.Name,
		Labels:              fields.Labels,
		ParentID:            model.TicketID(fields.Parent.Key),
	}
	for _, component := range fields.Components {
		found.Components = append(found.Components, component.Name)
	}
	return found, nil
}
