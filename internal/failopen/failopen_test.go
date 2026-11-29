package failopen_test

import (
	"testing"

	"github.com/dagweave/dagweave/internal/failopen"
	"golang.org/x/tools/go/analysis/analysistest"
)

func TestAnalyzer(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), failopen.Analyzer, "decide")
}
