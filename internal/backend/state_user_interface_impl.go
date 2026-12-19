package backend

import (
	"context"

	"github.com/ProtonMail/gluon/db"
	"github.com/ProtonMail/gluon/imap"
	"github.com/ProtonMail/gluon/internal/ids"
	"github.com/ProtonMail/gluon/internal/state"
	"github.com/ProtonMail/gluon/internal/utils"
	"github.com/ProtonMail/gluon/store"
)

// StateUserInterfaceImpl should be used to interface with the user type from a State type. This is meant to control
// the API boundary layer.
type StateUserInterfaceImpl struct {
	u *user
	c state.Connector
}

func newStateUserInterfaceImpl(u *user, connector state.Connector) *StateUserInterfaceImpl {
	return &StateUserInterfaceImpl{u: u, c: connector}
}

func (s *StateUserInterfaceImpl) GetUserID() string {
	return s.u.userID
}

func (s *StateUserInterfaceImpl) GetDelimiter() string {
	return s.u.delimiter
}

func (s *StateUserInterfaceImpl) GetDB() db.Client {
	return s.u.db
}

func (s *StateUserInterfaceImpl) GetRemote() state.Connector {
	return s.c
}

func (s *StateUserInterfaceImpl) GetStore() *store.WriteControlledStore {
	return s.u.store
}

func (s *StateUserInterfaceImpl) QueueStateUpdatesAfterCommit(tx db.Transaction, except state.StateID, updates ...state.Update) {
	s.u.queueStateUpdateAfterCommit(tx, except, updates...)
}

func (s *StateUserInterfaceImpl) ReleaseState(ctx context.Context, st *state.State) error {
	return s.u.removeState(ctx, st)
}

func (s *StateUserInterfaceImpl) GenerateUIDValidity() (imap.UID, error) {
	return s.u.uidValidityGenerator.Generate()
}

func (s *StateUserInterfaceImpl) GetRecoveryMailboxID() db.MailboxIDPair {
	return db.MailboxIDPair{
		InternalID: s.u.recoveryMailboxID,
		RemoteID:   ids.GluonInternalRecoveryMailboxRemoteID,
	}
}

func (s *StateUserInterfaceImpl) GetRecoveredMessageHashesMap() *utils.MessageHashesMap {
	return s.u.recoveredMessageHashes
}
