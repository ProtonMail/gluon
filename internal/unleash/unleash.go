package unleash

var CapabilityKillSwitchMap = map[string]string{
	"IDLE": `InboxBridgeImapIdleCapabilityDisabled`, // maps to `imap.Idle`, removed dependency due to circular import

	// CONDSTORE (RFC 7162) is offered together with QRESYNC and ENABLE (RFC 5161), so this kill switch turns all of them
	// off. There is no separate switch for QRESYNC: a client that uses CONDSTORE without QRESYNC cannot learn about
	// expunged messages from the mod-sequences alone. Horde_Imap_Client, for instance, then keeps messages in its cache
	// that were deleted, because it only looks for them in the VANISHED response of a QRESYNC resynchronization.
	"CONDSTORE": `InboxBridgeImapCondstoreCapabilityDisabled`, // maps to `imap.CONDSTORE`.
}

type FeatureFlagValueProvider interface {
	GetFlagValue(key string) bool
}

type NullFeatureFlagProvider struct{}

func (n *NullFeatureFlagProvider) GetFlagValue(_ string) bool {
	return false
}
