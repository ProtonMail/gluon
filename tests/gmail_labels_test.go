package tests

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ProtonMail/gluon/connector"
	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/db_impl"
)

// These integration tests exercise the X-GM-EXT-1 Gmail label extension
// end-to-end (STORE / FETCH / SEARCH) through the dummy connector, which now
// stores labels as non-exclusive label mailboxes. This is the path Paperless-NGX
// uses to tag mail over Proton Bridge IMAP.

func TestGmailLabelsStoreFetchRoundTrip(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		// No labels initially.
		c.C(`A002 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ())`)
		c.OK(`A002`)

		// Apply two labels. STORE X-GM-LABELS emits no untagged FETCH (unlike
		// STORE FLAGS) — only the tagged OK.
		c.C(`A003 STORE 1 +X-GM-LABELS ("Paperless" "Invoices")`)
		c.OK(`A003`)

		// FETCH returns them sorted.
		c.C(`A004 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ("Invoices" "Paperless"))`)
		c.OK(`A004`)

		// Remove one label.
		c.C(`A005 STORE 1 -X-GM-LABELS ("Invoices")`)
		c.OK(`A005`)
		c.C(`A006 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ("Paperless"))`)
		c.OK(`A006`)

		// Remove the last label -> back to empty.
		c.C(`A007 STORE 1 -X-GM-LABELS ("Paperless")`)
		c.OK(`A007`)
		c.C(`A008 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ())`)
		c.OK(`A008`)
	})
}

// Python's imaplib (used by Paperless-NGX) sends the label without parentheses.
// This is the exact wire form Paperless emits, so it must round-trip.
func TestGmailLabelsBareLabelForm(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		c.C(`A002 STORE 1 +X-GM-LABELS Paperless`)
		c.OK(`A002`)

		c.C(`A003 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ("Paperless"))`)
		c.OK(`A003`)
	})
}

func TestGmailLabelsWithSpaces(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		c.C(`A002 STORE 1 +X-GM-LABELS ("Label With Spaces")`)
		c.OK(`A002`)

		c.C(`A003 FETCH 1 (X-GM-LABELS)`)
		c.S(`* 1 FETCH (X-GM-LABELS ("Label With Spaces"))`)
		c.OK(`A003`)
	})
}

func TestGmailLabelsMultipleMessages(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")
		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 2@pm.me`)).expect("OK")
		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 3@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		// Label a range of messages in one STORE.
		c.C(`A002 STORE 1:3 +X-GM-LABELS ("Paperless")`)
		c.OK(`A002`)

		c.C(`A003 FETCH 1:3 (X-GM-LABELS)`)
		c.S(
			`* 1 FETCH (X-GM-LABELS ("Paperless"))`,
			`* 2 FETCH (X-GM-LABELS ("Paperless"))`,
			`* 3 FETCH (X-GM-LABELS ("Paperless"))`,
		)
		c.OK(`A003`)
	})
}

// Without a +/- prefix, STORE X-GM-LABELS replaces the label set, just as STORE
// FLAGS replaces the flags.
func TestGmailLabelsStoreReplace(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")
		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 2@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		// Only the first message starts out with labels.
		c.C(`A002 STORE 1 +X-GM-LABELS ("Invoices" "Paperless")`)
		c.OK(`A002`)

		// "Paperless" stays, "Invoices" goes and "Archive" is new.
		c.C(`A003 STORE 1:2 X-GM-LABELS ("Paperless" "Archive")`)
		c.OK(`A003`)

		c.C(`A004 FETCH 1:2 (X-GM-LABELS)`)
		c.S(
			`* 1 FETCH (X-GM-LABELS ("Archive" "Paperless"))`,
			`* 2 FETCH (X-GM-LABELS ("Archive" "Paperless"))`,
		)
		c.OK(`A004`)

		// An empty list clears the labels, but only on the addressed message.
		c.C(`A005 STORE 1 X-GM-LABELS ()`)
		c.OK(`A005`)

		c.C(`A006 FETCH 1:2 (X-GM-LABELS)`)
		c.S(
			`* 1 FETCH (X-GM-LABELS ())`,
			`* 2 FETCH (X-GM-LABELS ("Archive" "Paperless"))`,
		)
		c.OK(`A006`)
	})
}

// SEARCH X-GM-LABELS and its negation are how Paperless-NGX finds untagged mail
// (NOT X-GM-LABELS "<tag>") and verifies tagging. The connector pushes the label
// mailbox + membership asynchronously, so we flush before searching.
func TestGmailLabelsSearchRoundTrip(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t, withGmailExtension()), func(c *testConnection, s *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")
		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 2@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		// Before tagging, nothing matches and everything is "not labelled".
		c.C(`A002 SEARCH X-GM-LABELS "Paperless"`)
		c.S(`* SEARCH`)
		c.OK(`A002`)

		// Tag only the first message.
		c.C(`A003 STORE 1 +X-GM-LABELS ("Paperless")`)
		c.OK(`A003`)

		// Make the connector-pushed label mailbox + membership visible.
		s.flush("user")

		c.C(`A004 SEARCH X-GM-LABELS "Paperless"`)
		c.S(`* SEARCH 1`)
		c.OK(`A004`)

		// The dedupe query Paperless-NGX issues: everything NOT yet tagged.
		c.C(`A005 SEARCH NOT X-GM-LABELS "Paperless"`)
		c.S(`* SEARCH 2`)
		c.OK(`A005`)
	})
}

// failingLookupDB wraps a database so that a test can make the mailbox lookup
// behind SEARCH X-GM-LABELS fail on demand.
type failingLookupDB struct {
	db.ClientInterface

	lookupErr atomic.Pointer[error]
}

func (f *failingLookupDB) New(path string, userID string) (db.Client, bool, error) {
	client, isNew, err := f.ClientInterface.New(path, userID)
	if err != nil {
		return nil, false, err
	}

	return &failingLookupClient{Client: client, parent: f}, isNew, nil
}

type failingLookupClient struct {
	db.Client

	parent *failingLookupDB
}

func (c *failingLookupClient) Read(ctx context.Context, op func(context.Context, db.ReadOnly) error) error {
	return c.Client.Read(ctx, func(ctx context.Context, read db.ReadOnly) error {
		return op(ctx, &failingLookupReadOnly{ReadOnly: read, parent: c.parent})
	})
}

type failingLookupReadOnly struct {
	db.ReadOnly

	parent *failingLookupDB
}

func (r *failingLookupReadOnly) GetMailboxIDFromRemoteID(ctx context.Context, mboxID imap.MailboxID) (imap.InternalMailboxID, error) {
	if err := r.parent.lookupErr.Load(); err != nil {
		return 0, *err
	}

	return r.ReadOnly.GetMailboxIDFromRemoteID(ctx, mboxID)
}

// A database failure must fail the SEARCH. Reporting "no matches" instead would
// turn NOT X-GM-LABELS, the dedupe query Paperless-NGX issues, into "no message
// is tagged yet".
func TestGmailLabelsSearchDatabaseFailure(t *testing.T) {
	database := &failingLookupDB{ClientInterface: db_impl.NewSQLiteDB()}
	options := defaultServerOptions(t, withGmailExtension(), withDatabase(database))

	runOneToOneTestWithAuth(t, options, func(c *testConnection, s *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		c.C(`A002 STORE 1 +X-GM-LABELS ("Paperless")`)
		c.OK(`A002`)

		s.flush("user")

		lookupErr := errors.New("simulated database failure")
		database.lookupErr.Store(&lookupErr)

		c.C(`A003 SEARCH X-GM-LABELS "Paperless"`)
		c.Sx(`A003 NO`)

		c.C(`A004 SEARCH NOT X-GM-LABELS "Paperless"`)
		c.Sx(`A004 NO`)

		// A label whose mailbox has not been synced yet is not a failure: no local
		// message can carry it.
		database.lookupErr.Store(&db.ErrNotFound)

		c.C(`A005 SEARCH X-GM-LABELS "Paperless"`)
		c.S(`* SEARCH`)
		c.OK(`A005`)

		database.lookupErr.Store(nil)

		c.C(`A006 SEARCH NOT X-GM-LABELS "Paperless"`)
		c.S(`* SEARCH`)
		c.OK(`A006`)
	})
}

// With the Gmail extension disabled (the default), the X-GM-EXT-1 capability is
// not advertised and the X-GM-LABELS STORE/FETCH/SEARCH commands are rejected
// with BAD even if a non-compliant client sends them anyway.
func TestGmailLabelsRejectedWhenDisabled(t *testing.T) {
	runOneToOneTestWithAuth(t, defaultServerOptions(t), func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		c.C(`A002 STORE 1 +X-GM-LABELS ("Paperless")`)
		c.Sx(`A002 BAD`)

		c.C(`A003 FETCH 1 (X-GM-LABELS)`)
		c.Sx(`A003 BAD`)

		c.C(`A004 SEARCH X-GM-LABELS "Paperless"`)
		c.Sx(`A004 BAD`)

		c.C(`A005 SEARCH NOT X-GM-LABELS "Paperless"`)
		c.Sx(`A005 BAD`)
	})
}

// gmailUnawareConnector wraps a Connector but deliberately does not implement
// connector.GmailLabelConnector: embedding the interface promotes only the core
// methods, leaving the optional X-GM-EXT-1 interface unsatisfied.
type gmailUnawareConnector struct {
	Connector
}

type gmailUnawareConnectorBuilder struct{}

func (*gmailUnawareConnectorBuilder) New(
	usernames []string,
	password []byte,
	period time.Duration,
	flags, permFlags, attrs imap.FlagSet,
) Connector {
	return &gmailUnawareConnector{
		Connector: connector.NewDummy(usernames, password, period, flags, permFlags, attrs),
	}
}

// TestGmailLabelsConnectorWithoutSupport covers the misconfiguration where the
// server enables the extension but the connector does not implement
// GmailLabelConnector. Every X-GM-LABELS operation must fail loudly rather than
// answer with plausible-looking data — in particular SEARCH, where reporting "no
// matches" would make NOT X-GM-LABELS match every message in the mailbox.
func TestGmailLabelsConnectorWithoutSupport(t *testing.T) {
	options := defaultServerOptions(t, withGmailExtension(), withConnectorBuilder(&gmailUnawareConnectorBuilder{}))

	runOneToOneTestWithAuth(t, options, func(c *testConnection, _ *testSession) {
		c.C("b001 CREATE saved-messages")
		c.S("b001 OK CREATE")

		c.doAppend(`saved-messages`, buildRFC5322TestLiteral(`To: 1@pm.me`)).expect("OK")

		c.C(`A001 SELECT saved-messages`)
		c.Se(`A001 OK [READ-WRITE] SELECT`)

		c.C(`A002 STORE 1 +X-GM-LABELS ("Paperless")`)
		c.Sx(`A002 NO`)

		c.C(`A003 FETCH 1 (X-GM-LABELS)`)
		c.Sx(`A003 NO`)

		c.C(`A004 SEARCH X-GM-LABELS "Paperless"`)
		c.Sx(`A004 NO`)

		c.C(`A005 SEARCH NOT X-GM-LABELS "Paperless"`)
		c.Sx(`A005 NO`)
	})
}
