package core

import (
	"errors"
	"io"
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
	case strings.HasPrefix(msg, "auth:"),
		strings.HasPrefix(msg, "tls:") && (errors.Is(err, io.EOF) || strings.Contains(msg, "reset") || strings.Contains(msg, "aborted")):
		// Hung up before answering: that is what a locked-out address sees.
		return "The other side hung up. After 5 wrong passwords it blocks you for 5 minutes. Otherwise, check that the password and encryption settings match."
	case strings.HasPrefix(msg, "tls:"):
		return "The other side did not answer with encryption. Check that both sides use the same encryption setting."
	case errors.As(err, &dns):
		return "No computer was found with that name."
	case isTimeout(err), strings.Contains(msg, "no route to host"), strings.Contains(msg, "unreachable"):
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
