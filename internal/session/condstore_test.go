package session

import (
	"testing"

	"github.com/ProtonMail/gluon/imap/command"
	"github.com/stretchr/testify/require"
)

func TestSearchKeysUseModSeq(t *testing.T) {
	require.False(t, searchKeysUseModSeq(nil))
	require.False(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeySeen{}}))

	require.True(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeyModSeq{Value: 1}}))
	require.True(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeySeen{}, &command.SearchKeyModSeq{Value: 1}}))

	// Nested keys.
	require.True(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeyNot{Key: &command.SearchKeyModSeq{Value: 1}}}))
	require.True(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeyOr{Key1: &command.SearchKeySeen{}, Key2: &command.SearchKeyModSeq{Value: 1}}}))
	require.True(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeyList{Keys: []command.SearchKey{
		&command.SearchKeySeen{},
		&command.SearchKeyNot{Key: &command.SearchKeyOr{Key1: &command.SearchKeySeen{}, Key2: &command.SearchKeyModSeq{Value: 1}}},
	}}}))

	require.False(t, searchKeysUseModSeq([]command.SearchKey{&command.SearchKeyOr{Key1: &command.SearchKeySeen{}, Key2: &command.SearchKeyFlagged{}}}))
}
