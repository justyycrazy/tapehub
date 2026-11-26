package domain

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

func TestSiblingPythonModelContract(t *testing.T) {
	repository := os.Getenv("TAPEHUB_ADAPTER_REPO")
	if repository == "" {
		repository = filepath.Join("..", "..", "..", "tapehub-adapter")
	}
	if info, err := os.Stat(repository); err != nil || !info.IsDir() {
		if os.Getenv("TAPEHUB_REQUIRE_SIBLING_CONTRACT") == "1" {
			t.Fatal("sibling tapehub-adapter is required")
		}
		t.Skip("sibling tapehub-adapter is unavailable")
	}
	uv, err := exec.LookPath("uv")
	if err != nil {
		if os.Getenv("TAPEHUB_REQUIRE_SIBLING_CONTRACT") == "1" {
			t.Fatal("uv is required for the sibling contract test")
		}
		t.Skip("uv is unavailable for the sibling contract test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	probe := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "-c", "import tapehub_adapter_common.models")
	probe.Dir = repository
	if output, err := probe.CombinedOutput(); err != nil {
		if os.Getenv("TAPEHUB_REQUIRE_SIBLING_CONTRACT") == "1" {
			t.Fatalf("sibling Python environment is required without sync: %v: %s", err, output)
		}
		t.Skipf("sibling Python environment is unavailable without sync: %v: %s", err, output)
	}

	inputs := []string{
		"cn-shfe-cu2701", "global-otc-audusd", "US-NASDAQ-BRK.B", "CN-DCE-M2701C3500.5",
		"CN-SSE", "1CN-SSE-600000", "CN-SSE-600 000", "CN-SSE-600000-EXTRA",
	}
	encodedInputs, err := json.Marshal(inputs)
	if err != nil {
		t.Fatal(err)
	}
	const script = `import json
import sys
from pydantic import ValidationError
from tapehub_adapter_common.models import Adjust, AssetType, Instrument

def normalize(value):
    try:
        return Instrument.parse(value).code
    except ValidationError:
        return None

inputs = json.loads(sys.argv[1])
print(json.dumps({
    "assets": [item.value for item in AssetType],
    "adjusts": [item.value for item in Adjust],
    "instruments": {value: normalize(value) for value in inputs},
}))`
	command := exec.CommandContext(ctx, uv, "run", "--no-sync", "python", "-c", script, string(encodedInputs))
	command.Dir = repository
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("sibling contract execution failed: %v: %s", err, output)
	}
	var result struct {
		Assets      []string           `json:"assets"`
		Adjusts     []string           `json:"adjusts"`
		Instruments map[string]*string `json:"instruments"`
	}
	if err := json.Unmarshal(output, &result); err != nil {
		t.Fatalf("invalid sibling contract output %q: %v", output, err)
	}
	assets := registryNames(assetTypes)
	adjusts := registryNames(adjustments)
	sort.Strings(result.Assets)
	sort.Strings(result.Adjusts)
	if !equalStrings(assets, result.Assets) {
		t.Errorf("asset types differ: Go %v, Python %v", assets, result.Assets)
	}
	if !equalStrings(adjusts, result.Adjusts) {
		t.Errorf("adjustments differ: Go %v, Python %v", adjusts, result.Adjusts)
	}
	for _, input := range inputs {
		instrument, goErr := ParseInstrument(input)
		pythonCode := result.Instruments[input]
		if goErr != nil && pythonCode != nil {
			t.Errorf("%s: Go rejected but Python accepted %q", input, *pythonCode)
			continue
		}
		if goErr == nil && pythonCode == nil {
			t.Errorf("%s: Go accepted %q but Python rejected", input, instrument.Code())
			continue
		}
		if goErr == nil && instrument.Code() != *pythonCode {
			t.Errorf("%s: Go code %q, Python code %q", input, instrument.Code(), *pythonCode)
		}
	}
}

func registryNames[T ~string](registry map[T]struct{}) []string {
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, string(name))
	}
	sort.Strings(names)
	return names
}

func equalStrings(left, right []string) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}
