package decompiler

import (
	"strings"
	"testing"
)

// dagBoolWords names a task, template, label, parameter and artifact with bool words.
const dagBoolWords = `apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: bool-words
  labels:
    n: y
spec:
  entrypoint: main
  arguments:
    parameters:
    - name: off
      value: no
  templates:
  - name: main
    dag:
      tasks:
      - name: n
        template: y
  - name: y
    outputs:
      artifacts:
      - name: no
        path: /tmp/out
    container:
      image: alpine:3.6
      command: [sh]
`

func TestBoolWordNamesRoundTrip(t *testing.T) {
	wf, err := Decompile([]byte(dagBoolWords))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].ID != "n" || wf.Nodes[0].SourceTemplate != "y" {
		t.Errorf("task or template name lost, got nodes %+v", wf.Nodes)
	}

	got := roundTrip(t, dagBoolWords)
	for _, want := range []string{
		`name: "n"`,        // dag task
		`"n": "y"`,         // label key and value
		`name: "off"`,      // workflow parameter
		`value: "no"`,      // parameter value
		`name: "no"`,       // output artifact
		"name: bool-words", // an ordinary name stays bare
	} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip lost %s:\n%s", want, got)
		}
	}
	if strings.Contains(got, `"false"`) || strings.Contains(got, `"true"`) {
		t.Errorf("round-trip turned a name into a boolean:\n%s", got)
	}
}

// A step name hides behind wfv1.ParallelSteps' own unmarshaler, so a bare n fails without the rescue.
func TestBoolWordStepNameDecodes(t *testing.T) {
	wf, err := Decompile([]byte(`apiVersion: argoproj.io/v1alpha1
kind: WorkflowTemplate
metadata:
  name: bool-step
spec:
  entrypoint: main
  templates:
  - name: main
    steps:
    - - name: n
        template: leaf
  - name: leaf
    container:
      image: alpine:3.6
      command: [sh]
`))
	if err != nil {
		t.Fatalf("decompile: %v", err)
	}
	if len(wf.Nodes) != 1 || wf.Nodes[0].ID != "n" {
		t.Errorf("step name lost, got nodes %+v", wf.Nodes)
	}
}

func TestQuoteYAML11BoolsKeepsRealBooleans(t *testing.T) {
	src := "spec:\n  archiveLogs: yes\n  templates:\n  - daemon: on\n    container:\n      tty: off\n"
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a real boolean:\ngot:\n%s\nwant:\n%s", got, src)
	}
}

func TestQuoteYAML11BoolsQuotesOnlyNames(t *testing.T) {
	got := string(quoteYAML11Scalars([]byte("archiveLogs: yes\nname: n\nimage: alpine\n")))
	want := "archiveLogs: yes\nname: 'n'\nimage: alpine\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

// dagNumberWords carries a bitmask, a file mode, a padded id and two versions.
const dagNumberWords = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: number-words
  annotations:
    version: 1.10
spec:
  entrypoint: main
  arguments:
    parameters:
    - name: mask
      value: 0x10
    - name: mode
      value: 0755
    - name: id
      value: 007
    - name: scale
      value: 1e3
  templates:
  - name: main
    container:
      image: alpine:3.6
      command: [sh]
`

func TestNumberLookingValuesRoundTrip(t *testing.T) {
	got := roundTrip(t, dagNumberWords)
	for _, want := range []string{
		`value: "0x10"`,
		`value: "0755"`,
		`value: "007"`,
		`value: "1e3"`,
		`version: "1.10"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip lost %s:\n%s", want, got)
		}
	}
	for _, gone := range []string{`"16"`, `"493"`, `"7"`, `"1000"`, `"1.1"`} {
		if strings.Contains(got, gone) {
			t.Errorf("round-trip respelled a value as %s:\n%s", gone, got)
		}
	}
}

// Argo holds far more numbers than strings, so this is the guard that matters.
func TestQuoteYAML11ScalarsKeepsRealNumbers(t *testing.T) {
	src := `spec:
  parallelism: 010
  activeDeadlineSeconds: 1.0
  priority: 0x10
  templates:
  - retryStrategy:
      limit: 0x10
    container:
      ports:
      - containerPort: 0755
      livenessProbe:
        httpGet:
          port: 007
        periodSeconds: 1.0
`
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a real number:\ngot:\n%s\nwant:\n%s", got, src)
	}
}

// A number that already reads back as itself is left bare wherever it sits.
func TestQuoteYAML11ScalarsLeavesPlainNumbersBare(t *testing.T) {
	src := "spec:\n  parallelism: 5\n  arguments:\n    parameters:\n    - name: p\n      value: 100\n      default: 3.14\n"
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a plain number:\ngot:\n%s\nwant:\n%s", got, src)
	}
}

func TestQuoteYAML11ScalarsQuotesOnlyStringFields(t *testing.T) {
	got := string(quoteYAML11Scalars([]byte("parallelism: 010\nvalue: 0x10\nimage: alpine\n")))
	want := "parallelism: 010\nvalue: '0x10'\nimage: alpine\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
}

const dagCasedBools = `apiVersion: argoproj.io/v1alpha1
kind: Workflow
metadata:
  name: cased-bools
  labels:
    flag: True
spec:
  entrypoint: main
  arguments:
    parameters:
    - name: upper
      value: TRUE
    - name: title
      value: True
    - name: falsey
      value: False
    - name: plain
      value: true
  templates:
  - name: main
    container:
      image: alpine:3.6
      command: [sh]
`

func TestCasedBoolValuesRoundTrip(t *testing.T) {
	got := roundTrip(t, dagCasedBools)
	for _, want := range []string{
		`value: "TRUE"`,
		`value: "True"`,
		`value: "False"`,
		`flag: "True"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("round-trip lost %s:\n%s", want, got)
		}
	}
}

func TestQuoteYAML11ScalarsKeepsRealBooleansCased(t *testing.T) {
	src := "spec:\n  archiveLogs: True\n  templates:\n  - daemon: FALSE\n    container:\n      tty: True\n"
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a real boolean:\ngot:\n%s\nwant:\n%s", got, src)
	}
}

func TestQuoteYAML11ScalarsLeavesLowercaseBoolsBare(t *testing.T) {
	src := "value: true\nname: false\nimage: alpine\n"
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a canonical boolean:\ngot:\n%s\nwant:\n%s", got, src)
	}
}

// Quoting a null would hand every nullable field the word instead of the absence.
func TestQuoteYAML11ScalarsLeavesNullsAlone(t *testing.T) {
	src := "value: ~\nother: null\n"
	if got := string(quoteYAML11Scalars([]byte(src))); got != src {
		t.Errorf("quoted a null:\ngot:\n%s\nwant:\n%s", got, src)
	}
}
