package core

import (
	"errors"
	"net"
	"strings"
)

// ExplainConnect turns a Connect error into a sentence that says what to try.
func ExplainConnect(err error) string {
	var dns *net.DNSError
	msg := err.Error()
	switch {
	case errors.Is(err, errAuthFailed):
		return "The password was not accepted. Check it with the person sharing."
	case strings.Contains(msg, "does not match pin"):
		return "This is not the computer that made the invite code, or sharing was restarted. Ask for a new code."
	case strings.HasPrefix(msg, "tls:"):
		return "The other side did not answer with encryption. Check that both sides use the same encryption setting."
	case strings.HasPrefix(msg, "auth:"):
		return "The other side closed the connection. It may not expect a password, or it locked you out after wrong ones."
	case errors.As(err, &dns):
		return "No computer was found with that name."
	case isTimeout(err):
		return "No answer. Check the address, that both computers are on the same network, and the other side's firewall."
	case strings.Contains(msg, "refused"):
		return "That computer is reachable, but nothing is being shared on this port."
	}
	return "Could not connect: " + msg
}

func isTimeout(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
