package session

import (
	"fmt"
	"io"
	"log"
	"strings"
)

func writeLog(w io.Writer, leader, sessionID, line string) {
	line = strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(line), "\r", `\r`), "\n", `\n`), "\t", `\t`)

	if len(line) > maxLineLength {
		line = line[:maxLineLength] + "..."
	}

	if _, err := fmt.Fprintf(w, "%v[%v]: %v\n", leader, sessionID, line); err != nil {
		log.Printf("gluon: failed to write log: %v", err)
	}
}

// redactCredentials returns the client input as it should appear in the IMAP log. LOGIN and
// AUTHENTICATE carry the user password in the command line itself, so for those only the tag
// and the command name are kept. tag and cmd are what the parser read, cmd in lower case.
func redactCredentials(line []byte, tag, cmd string) string {
	if cmd != "login" && cmd != "authenticate" {
		return string(line)
	}

	return fmt.Sprintf("%v %v <REDACTED>", tag, strings.ToUpper(cmd))
}
