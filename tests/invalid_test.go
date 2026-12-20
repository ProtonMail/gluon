package tests

import (
	"testing"
)

func TestInvalidIMAPCommandBadTag(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		c.C("A006 RANDOMGIBBERISHTHATDOESNOTMAKEAVALIDIMAPCOMMAND").BAD("A006")
	})
}

func TestInvalidIMAPCommandTrailingInputKeepsTag(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, s *testSession) {
		c.C("A1 NOOP foo").BAD("A1")
		c.C("A2 SELECT INBOX (FOO)").BAD("A2")

		// The session must keep handling commands after the failed parse.
		c.C("A3 NOOP").OK("A3")
	})
}
