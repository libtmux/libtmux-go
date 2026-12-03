package tmux

import "testing"

func TestGeneratedOptionMetadataCountsAndVersions(t *testing.T) {
	t.Parallel()

	if generatedOptionSpecSchema != 2 {
		t.Fatalf("generatedOptionSpecSchema = %d, want 2", generatedOptionSpecSchema)
	}
	if generatedOptionSourceTag != "3.8" {
		t.Fatalf("generatedOptionSourceTag = %q, want 3.8", generatedOptionSourceTag)
	}
	if generatedOptionFeatureFloor.String() != "3.3a" || generatedOptionFeatureCeiling.String() != "3.8" {
		t.Fatalf(
			"generated feature range = %s..%s, want 3.3a..3.8",
			generatedOptionFeatureFloor,
			generatedOptionFeatureCeiling,
		)
	}
	if len(generatedOptionDefinitions) != 183 || len(generatedHookDefinitions) != 90 {
		t.Fatalf(
			"definition counts = %d options, %d hooks, want 183, 90",
			len(generatedOptionDefinitions),
			len(generatedHookDefinitions),
		)
	}

	counts := [...]int{
		generatedServerOptionCount,
		generatedSessionOptionCount,
		generatedWindowOptionCount,
		generatedPaneOptionCount,
		generatedServerHookCount,
		generatedSessionHookCount,
		generatedWindowHookCount,
		generatedPaneHookCount,
	}
	want := [...]int{47, 55, 84, 22, 63, 63, 27, 19}
	if counts != want {
		t.Fatalf("generated scope counts = %v, want %v", counts, want)
	}
}
