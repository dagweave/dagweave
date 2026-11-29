// The failopen pass as its own binary, so make failopen runs it the way CI does.
package main

import (
	"github.com/dagweave/dagweave/internal/failopen"
	"golang.org/x/tools/go/analysis/singlechecker"
)

func main() { singlechecker.Main(failopen.Analyzer) }
