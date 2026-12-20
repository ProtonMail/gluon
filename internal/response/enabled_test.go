package response

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEnabled(t *testing.T) {
	assert.Equal(t, `* ENABLED CONDSTORE QRESYNC`, Enabled("CONDSTORE", "QRESYNC").String())
}

func TestEnabledEmpty(t *testing.T) {
	assert.Equal(t, `* ENABLED`, Enabled().String())
}
