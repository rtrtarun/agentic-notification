package notification

type AgentInfo struct {
	Name  string `json:"name"`
	Owner string `json:"owner,omitempty"`
	Group string `json:"group,omitempty"`
}

type NotificationRequest struct {
	Agent            AgentInfo `json:"agent"`
	Title            string    `json:"title"`
	Message          string    `json:"message"`
	EmailRecipients  []string  `json:"emailRecipients,omitempty"`
	SlackWebhookURLs []string  `json:"slackWebhookUrls,omitempty"`
	TeamsWebhookURLs []string  `json:"teamsWebhookUrls,omitempty"`
	// SMSRecipients are E.164 numbers. Only the server fills this in from its own
	// configuration; the public API rejects it (see Limits.Validate).
	SMSRecipients []string `json:"smsRecipients,omitempty"`
	// SlackUserIDs are Slack user ids to direct-message through the deployment's Slack bot. Only
	// the server fills this in, from a tenant person's contact; json:"-" keeps it out of the
	// public /notify body, so a caller can never aim the bot at someone.
	SlackUserIDs []string `json:"-"`
	// Actions are the link buttons of a Slack direct message. Only the server fills them in. A
	// URL here can carry an action token (a secret): nothing may log or put one in an error.
	Actions []ActionLink `json:"-"`
}

// ActionLink is one link button of a message: what the person sees and where it goes.
type ActionLink struct {
	// Key is the action key; a Slack button's action_id is derived from it.
	Key string
	// Label is the button text.
	Label string
	// URL is the link; for a tokenized action it holds a secret.
	URL string
}
