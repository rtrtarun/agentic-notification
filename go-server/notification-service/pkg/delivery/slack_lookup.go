package delivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// slackUserNotFound is the Slack error code for an address that no account uses.
const slackUserNotFound = "users_not_found"

// ByEmail returns the Slack user ID of the account that uses email. It returns "" if there is no
// account or if the account is deactivated. It calls users.lookupByEmail. The bot must have the
// users:read.email scope. The address goes in the request body, not in the URL. No error holds it.
func (p *SlackBotProvider) ByEmail(ctx context.Context, email string) (string, error) {
	form := url.Values{"email": {email}}.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/users.lookupByEmail", strings.NewReader(form))
	if err != nil {
		return "", errors.New("build slack request")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := p.client.Do(req)
	if err != nil {
		return "", p.transportError(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxSlackResponseBytes))
	var reply struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
		User  struct {
			ID      string `json:"id"`
			Deleted bool   `json:"deleted"`
		} `json:"user"`
	}
	decodeErr := json.Unmarshal(data, &reply)
	if decodeErr == nil && resp.StatusCode == http.StatusOK && reply.OK {
		if reply.User.Deleted {
			return "", nil
		}
		if !slackUserPattern.MatchString(reply.User.ID) {
			return "", fmt.Errorf("%w: slack returned no user id", ErrPermanent)
		}
		return reply.User.ID, nil
	}
	if reply.Error == slackUserNotFound {
		return "", nil
	}
	if err := p.outcome(resp, data); err != nil {
		return "", err
	}
	return "", errors.New("slack returned an unreadable answer")
}
