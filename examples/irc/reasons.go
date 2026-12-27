package irc

// Quit reasons fixed by the close policy in holly/closer.holly. Socket and quit causes
// bring their own text.
const (
	ReasonSendQ       = "Max SendQ exceeded"
	ReasonPingTimeout = "Ping timeout"
)
