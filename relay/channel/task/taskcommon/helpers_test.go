package taskcommon

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateOmniReferenceTaskType(t *testing.T) {
	require.NoError(t, ValidateOmniReferenceTaskType(nil))

	for _, value := range []string{"auto", "reference", "edit", "extend"} {
		t.Run("accept_"+value, func(t *testing.T) {
			require.NoError(t, ValidateOmniReferenceTaskType(&value))
		})
	}

	for _, value := range []string{"", "editing", "REFERENCE", " reference "} {
		t.Run("reject_"+value, func(t *testing.T) {
			err := ValidateOmniReferenceTaskType(&value)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "omni_reference_task_type")
		})
	}
}
