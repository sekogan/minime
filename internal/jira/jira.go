// Package jira looks up and searches tickets in Jira Cloud.
//
// A lookup calls "GET <base address>/rest/api/3/issue/<ID>". A search
// calls "GET <base address>/rest/api/3/search/jql". The client signs in
// with HTTP Basic auth. The user name is the account email and the
// password is the API token. A scoped token needs the base address
// "https://api.atlassian.com/ex/jira/<cloud ID>" and the scope
// "read:jira-work". Jira answers 404 for an ID that does not exist and
// for a ticket that the account may not see.
package jira

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/sekogan/minime/internal/model"
)

// RequestTimeout is the longest time that one request may take.
const RequestTimeout = 10 * time.Second

const (
	issuePath        = "/rest/api/3/issue/"
	issueFields      = "summary,issuetype,priority,updated"
	maxResponseBytes = 1 << 20
	httpsScheme      = "https"
	maxRedirects     = 10
	// timeLayout is the format of a time in Jira, for example
	// "2026-01-31T09:18:00.000+0100".
	timeLayout = "2006-01-02T15:04:05.000Z0700"
)

var (
	ticketIDPattern = regexp.MustCompile(`^[A-Z][A-Z0-9_]*-[0-9]+$`)

	errBadAddress  = errors.New("bad Jira address")
	errBadTicketID = errors.New("not a Jira ticket ID")
	errEmptyToken  = errors.New("the Jira token file is empty")
	errRejected    = errors.New("the account email or the token was rejected by Jira")
	errBadResponse = errors.New("unexpected answer from Jira")
)

// Config holds the settings of the client.
type Config struct {
	// URL is the base address for API calls, without the API path.
	URL string
	// User is the account email that goes with the token.
	User string
	// TokenPath is the file that holds the API token.
	TokenPath string
	// Transport sends the requests. It has the meaning of the field
	// Transport of http.Client. Nil means the default transport of
	// net/http.
	Transport http.RoundTripper
}

// Client looks up and searches tickets in Jira.
type Client struct {
	baseURL   *url.URL
	user      string
	tokenPath string
	http      *http.Client
}

// New returns a client. The address, the user and the token path are
// required. The address must be an absolute HTTPS address, because each
// request carries the token.
func New(config Config) (*Client, error) {
	switch {
	case config.URL == "":
		return nil, fmt.Errorf("%w: Jira address", model.ErrMissingInput)
	case config.User == "":
		return nil, fmt.Errorf("%w: Jira account email", model.ErrMissingInput)
	case config.TokenPath == "":
		return nil, fmt.Errorf("%w: Jira token path", model.ErrMissingInput)
	}
	baseURL, err := url.Parse(strings.TrimRight(config.URL, "/"))
	if err != nil {
		return nil, fmt.Errorf("%w %q: %w", errBadAddress, config.URL, err)
	}
	if baseURL.Scheme != httpsScheme || baseURL.Host == "" || baseURL.User != nil || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, fmt.Errorf("%w %q: want an address such as https://api.atlassian.com/ex/jira/<cloud ID>", errBadAddress, baseURL.Redacted())
	}
	return &Client{
		baseURL:   baseURL,
		user:      config.User,
		tokenPath: config.TokenPath,
		http: &http.Client{
			Timeout:       RequestTimeout,
			Transport:     config.Transport,
			CheckRedirect: checkRedirect,
		},
	}, nil
}

func checkRedirect(request *http.Request, via []*http.Request) error {
	if request.URL.Scheme != httpsScheme {
		return fmt.Errorf("%w: a redirect to %q", errBadAddress, request.URL.Redacted())
	}
	if len(via) >= maxRedirects {
		return fmt.Errorf("%w: more than %d redirects", errBadResponse, maxRedirects)
	}
	return nil
}

// issueTypeKinds maps the name of an issue type in lower case to its
// kind. A Jira site can define its own issue types. A type without an
// entry is of the kind model.TicketKindOther.
var issueTypeKinds = map[string]model.TicketKind{
	"bug":            model.TicketKindBug,
	"task":           model.TicketKindTask,
	"technical task": model.TicketKindTask,
	"story":          model.TicketKindStory,
	"epic":           model.TicketKindEpic,
	"sub-task":       model.TicketKindSubtask,
	"subtask":        model.TicketKindSubtask,
}

func kindFromIssueType(name string) model.TicketKind {
	kind, ok := issueTypeKinds[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return model.TicketKindOther
	}
	return kind
}

// priorityNames maps the name of a Jira priority in lower case to its
// priority. A Jira site can define its own priority names. The map holds
// the names of the default schemes of Jira Cloud and of older Jira. A
// name without an entry gives model.NoPriority.
var priorityNames = map[string]model.Priority{
	"blocker":  model.PriorityBlocker,
	"highest":  model.PriorityBlocker,
	"critical": model.PriorityCritical,
	"high":     model.PriorityCritical,
	"major":    model.PriorityMajor,
	"medium":   model.PriorityMajor,
	"minor":    model.PriorityMinor,
	"trivial":  model.PriorityMinor,
	"low":      model.PriorityMinor,
	"lowest":   model.PriorityMinor,
}

func priorityFromName(name string) model.Priority {
	return priorityNames[strings.ToLower(strings.TrimSpace(name))]
}

// issue holds the fields of the Jira response that the client uses. A
// field that Jira sends as null or leaves out is empty.
type issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary    string   `json:"summary"`
		IssueType  named    `json:"issuetype"`
		Priority   named    `json:"priority"`
		Created    string   `json:"created"`
		Updated    string   `json:"updated"`
		Creator    account  `json:"creator"`
		Assignee   account  `json:"assignee"`
		Project    keyed    `json:"project"`
		Components []named  `json:"components"`
		Labels     []string `json:"labels"`
		Parent     keyed    `json:"parent"`
		Status     struct {
			Name     string `json:"name"`
			Category keyed  `json:"statusCategory"`
		} `json:"status"`
	} `json:"fields"`
}

type named struct {
	Name string `json:"name"`
}

type keyed struct {
	Key string `json:"key"`
}

type account struct {
	ID string `json:"accountId"`
}

// Fetch returns the ticket without its creation time. The ID is the key as
// Jira returns it. The error wraps model.ErrNotFound if Jira does not show
// the ticket.
func (c *Client) Fetch(ctx context.Context, id model.TicketID) (model.Ticket, error) {
	if !ticketIDPattern.MatchString(string(id)) {
		return model.Ticket{}, fmt.Errorf("%w: %q", errBadTicketID, id)
	}
	token, err := c.readToken()
	if err != nil {
		return model.Ticket{}, err
	}
	response, err := c.get(ctx, token, issuePath+string(id), url.Values{"fields": {issueFields}})
	if err != nil {
		return model.Ticket{}, fmt.Errorf("look up %s in Jira: %w", id, err)
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode == http.StatusNotFound {
		return model.Ticket{}, fmt.Errorf("ticket %q: %w. It does not exist in Jira, or the account may not see it", id, model.ErrNotFound)
	}
	var decoded issue
	err = decodeResponse(response, &decoded)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("look up %s: %w", id, err)
	}
	ticket, err := ticketFromIssue(decoded)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("look up %s: %w", id, err)
	}
	return ticket, nil
}

func (c *Client) get(ctx context.Context, token, path string, query url.Values) (*http.Response, error) {
	address := *c.baseURL
	address.Path = c.baseURL.Path + path
	address.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address.String(), nil)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(c.user, token)
	request.Header.Set("Accept", "application/json")
	return c.http.Do(request)
}

func decodeResponse(response *http.Response, target any) error {
	if response.StatusCode != http.StatusOK {
		return statusError(response)
	}
	err := json.NewDecoder(io.LimitReader(response.Body, maxResponseBytes)).Decode(target)
	if err != nil {
		return fmt.Errorf("%w: %w", errBadResponse, err)
	}
	return nil
}

func statusError(response *http.Response) error {
	switch response.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Errorf("%w. Jira answered %q", errRejected, response.Status)
	default:
		return fmt.Errorf("%w %q", errBadResponse, response.Status)
	}
}

// readToken reads the token from its file. The error never holds the
// content of the file.
func (c *Client) readToken() (string, error) {
	content, err := os.ReadFile(c.tokenPath)
	if err != nil {
		return "", fmt.Errorf("read the Jira token: %w", err)
	}
	token := strings.TrimSpace(string(content))
	if token == "" {
		return "", fmt.Errorf("%w: %s", errEmptyToken, c.tokenPath)
	}
	return token, nil
}

func ticketFromIssue(decoded issue) (model.Ticket, error) {
	ticket := model.Ticket{
		ID:       model.TicketID(decoded.Key),
		Title:    decoded.Fields.Summary,
		Type:     model.TicketType(decoded.Fields.IssueType.Name),
		Kind:     kindFromIssueType(decoded.Fields.IssueType.Name),
		Priority: priorityFromName(decoded.Fields.Priority.Name),
	}
	switch {
	case !ticketIDPattern.MatchString(string(ticket.ID)):
		return model.Ticket{}, fmt.Errorf("%w: the key %q", errBadResponse, decoded.Key)
	case ticket.Title == "":
		return model.Ticket{}, fmt.Errorf("%w: %s has no summary", errBadResponse, ticket.ID)
	case ticket.Type == "":
		return model.Ticket{}, fmt.Errorf("%w: %s has no issue type", errBadResponse, ticket.ID)
	}
	updatedAt, err := time.Parse(timeLayout, decoded.Fields.Updated)
	if err != nil {
		return model.Ticket{}, fmt.Errorf("%w: the update time of %s: %w", errBadResponse, ticket.ID, err)
	}
	ticket.UpdatedAt = updatedAt
	return ticket, nil
}
