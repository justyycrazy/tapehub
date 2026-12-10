package contract

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/justyycrazy/tapehub/gateway/configs"
	"github.com/justyycrazy/tapehub/gateway/internal/providers"
)

func loadTestManifest(t *testing.T, name string) providers.Manifest {
	t.Helper()
	manifest, err := providers.LoadManifest(configs.FS, "providers/"+name+".yaml")
	if err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestManifestDigestIsDeterministicAndSemantic(t *testing.T) {
	manifest := loadTestManifest(t, "akshare")
	reordered := manifest
	reordered.Capabilities = slices.Clone(manifest.Capabilities)
	reordered.Operations = slices.Clone(manifest.Operations)
	slices.Reverse(reordered.Capabilities)
	slices.Reverse(reordered.Operations)
	reordered.Capabilities[0].Markets = canonicalStrings(reordered.Capabilities[0].Markets)
	if got, want := ManifestDigest(manifest), ManifestDigest(reordered); got != want {
		t.Fatalf("digest changed after reordering: %s != %s", got, want)
	}
	changed := manifest
	changed.DefaultVariant = "different"
	if ManifestDigest(manifest) == ManifestDigest(changed) {
		t.Fatal("semantic change did not change digest")
	}
}

func TestManifestDigestNormalizesTimeAndCollections(t *testing.T) {
	manifest := loadTestManifest(t, "akshare")
	manifest.DefaultVariantByAsset = nil
	other := manifest
	other.DefaultVariantByAsset = map[string]string{}
	other.Capabilities = slices.Clone(manifest.Capabilities)
	other.Capabilities[0].Exchanges = map[string][]string{}
	if got, want := ManifestDigest(manifest), ManifestDigest(other); got != want {
		t.Fatalf("nil/empty collection changed digest: %s != %s", got, want)
	}
	for index, entry := range other.Capabilities[0].Intervals {
		if entry.History.Start != nil {
			other.Capabilities[0].Intervals[index].History.Start = canonicalTime(entry.History.Start)
		}
	}
	if got, want := ManifestDigest(manifest), ManifestDigest(other); got != want {
		t.Fatalf("equivalent instant changed digest: %s != %s", got, want)
	}
}

func TestGeneratedArtifactsAreDeterministicAndChecked(t *testing.T) {
	first := t.TempDir()
	second := t.TempDir()
	goFirst := filepath.Join(first, "model.go")
	goSecond := filepath.Join(second, "model.go")
	pythonFirst := filepath.Join(first, "model.py")
	pythonSecond := filepath.Join(second, "model.py")
	if err := GenerateAll(first, goFirst, pythonFirst, false); err != nil {
		t.Fatal(err)
	}
	if err := GenerateAll(second, goSecond, pythonSecond, false); err != nil {
		t.Fatal(err)
	}
	for _, files := range [][2]string{
		{filepath.Join(first, "manifest.json"), filepath.Join(second, "manifest.json")},
		{filepath.Join(first, "vocabulary.json"), filepath.Join(second, "vocabulary.json")},
		{filepath.Join(first, "schemas", "market.json"), filepath.Join(second, "schemas", "market.json")},
		{filepath.Join(first, "golden", "protocol.json"), filepath.Join(second, "golden", "protocol.json")},
		{goFirst, goSecond}, {pythonFirst, pythonSecond},
	} {
		left, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		right, err := os.ReadFile(files[1])
		if err != nil {
			t.Fatal(err)
		}
		if string(left) != string(right) {
			t.Fatalf("generated files differ: %s and %s", files[0], files[1])
		}
	}
	if err := GenerateAll(first, goFirst, pythonFirst, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(goFirst, []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := GenerateAll(first, goFirst, pythonFirst, true); err == nil || !strings.Contains(err.Error(), "stale") {
		t.Fatalf("stale output was not rejected: %v", err)
	}
}

func TestManifestDigestGoldenValue(t *testing.T) {
	manifest := loadTestManifest(t, "akshare")
	if got := ManifestDigest(manifest); !strings.HasPrefix(got, "sha256:") || len(got) != 71 {
		t.Fatalf("invalid digest form: %s", got)
	}
}

func TestCanonicalTimeUsesInstant(t *testing.T) {
	value := time.Date(2026, 1, 1, 8, 0, 0, 0, time.FixedZone("UTC+8", 8*60*60))
	if got := canonicalTime(&value); got.Location() != time.UTC || !got.Equal(value) {
		t.Fatalf("unexpected canonical time: %v", got)
	}
}
