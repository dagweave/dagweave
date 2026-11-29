package expression

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"reflect"
	"strings"
)

// Try it runs Sprig on our server, so each run gets a size budget and at most
// four slow crypto calls. Argo has no such limits; under them the answer matches Argo's.
const (
	previewBudget = 4 << 20
	maxSlowCalls  = 4
)

var (
	errTooBig   = errors.New("too big to preview")
	errTooSlow  = errors.New("too many slow calls to preview")
	errBusy     = errors.New("slow calls busy")
	errNoLookup = errors.New("no DNS lookups in preview")
	errType     = reflect.TypeFor[error]()
	slowCalls   = make(chan struct{}, 2)
)

type meter struct {
	left, slow int
}

// spend takes n items of each bytes. n is a float so a huge count can't overflow.
func (m *meter) spend(n float64, each int) error {
	if n <= 0 {
		return nil
	}
	if n > float64(m.left/each) {
		return errTooBig
	}
	m.left -= int(n) * each
	return nil
}

// steps counts the numbers from start to stop by step.
func steps(start, stop, step int64) float64 {
	if step == 0 {
		return 0
	}
	return math.Abs(float64(stop)/float64(step)-float64(start)/float64(step)) + 1
}

// metered wraps f with the same arguments plus an error, so cost can refuse a
// call and after runs once it has.
func metered(f any, cost func(args []reflect.Value) error, after func()) any {
	fv := reflect.ValueOf(f)
	ft := fv.Type()
	in := make([]reflect.Type, ft.NumIn())
	for i := range in {
		in[i] = ft.In(i)
	}
	out := []reflect.Type{ft.Out(0), errType}
	return reflect.MakeFunc(reflect.FuncOf(in, out, ft.IsVariadic()), func(args []reflect.Value) []reflect.Value {
		if err := cost(args); err != nil {
			return []reflect.Value{reflect.Zero(out[0]), reflect.ValueOf(&err).Elem()}
		}
		if after != nil {
			defer after()
		}
		call := fv.Call
		if ft.IsVariadic() {
			call = fv.CallSlice
		}
		res := call(args)
		if len(res) == 1 {
			res = append(res, reflect.Zero(errType))
		}
		return res
	}).Interface()
}

// previewEnv is Argo's Sprig map for one Try it run, and expr's repeat to match.
func previewEnv() (sprig map[string]any, repeat func(string, int) (string, error)) {
	m := &meter{left: previewBudget}
	f := maps.Clone(sprigFuncs)
	count := func(each int) func([]reflect.Value) error {
		return func(a []reflect.Value) error { return m.spend(float64(a[0].Int()), each) }
	}
	f["repeat"] = metered(f["repeat"], func(a []reflect.Value) error {
		return m.spend(float64(a[0].Int()), max(len(a[1].String()), 1))
	}, nil)
	indent := func(a []reflect.Value) error {
		return m.spend(float64(a[0].Int()), strings.Count(a[1].String(), "\n")+1)
	}
	f["indent"] = metered(f["indent"], indent, nil)
	f["nindent"] = metered(f["nindent"], indent, nil)
	f["until"] = metered(f["until"], func(a []reflect.Value) error {
		return m.spend(math.Abs(float64(a[0].Int())), 8)
	}, nil)
	f["untilStep"] = metered(f["untilStep"], func(a []reflect.Value) error {
		return m.spend(steps(a[0].Int(), a[1].Int(), a[2].Int()), 8)
	}, nil)
	f["seq"] = metered(f["seq"], func(a []reflect.Value) error {
		p := a[0]
		switch p.Len() {
		case 1:
			return m.spend(steps(1, p.Index(0).Int(), 1), 20)
		case 2:
			return m.spend(steps(p.Index(0).Int(), p.Index(1).Int(), 1), 20)
		case 3:
			return m.spend(steps(p.Index(0).Int(), p.Index(2).Int(), p.Index(1).Int()), 20)
		}
		return nil
	}, nil)
	for _, name := range []string{"randAlpha", "randAlphaNum", "randAscii", "randNumeric"} {
		f[name] = metered(f[name], count(1), nil)
	}
	f["randBytes"] = metered(f["randBytes"], count(2), nil)
	slow := func([]reflect.Value) error {
		if m.slow++; m.slow > maxSlowCalls {
			return errTooSlow
		}
		select {
		case slowCalls <- struct{}{}:
			return nil
		default:
			return errBusy
		}
	}
	for _, name := range []string{"bcrypt", "htpasswd", "derivePassword", "genPrivateKey", "genCA", "genCAWithKey",
		"genSelfSignedCert", "genSelfSignedCertWithKey", "genSignedCert", "genSignedCertWithKey"} {
		f[name] = metered(f[name], slow, func() { <-slowCalls })
	}
	// Our DNS isn't the cluster's, so a lookup here would answer wrongly.
	f["getHostByName"] = func(string) (string, error) { return "", errNoLookup }

	// Stands in for expr's repeat, which caps repeats but not bytes.
	repeat = func(s string, n int) (string, error) {
		if n < 0 {
			return "", fmt.Errorf("invalid argument for repeat (expected positive integer, got %d)", n)
		}
		if n > 1e6 {
			return "", fmt.Errorf("memory budget exceeded")
		}
		if err := m.spend(float64(n), max(len(s), 1)); err != nil {
			return "", err
		}
		return strings.Repeat(s, n), nil
	}
	return f, repeat
}
