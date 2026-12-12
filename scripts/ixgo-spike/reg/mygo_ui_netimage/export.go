// export by github.com/goplus/ixgo/cmd/qexp

package netimage

import (
	q "github.com/egoist/mygo/ui/netimage"

	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "netimage",
		Path: "github.com/egoist/mygo/ui/netimage",
		Deps: map[string]string{
			"bytes":                     "bytes",
			"context":                   "context",
			"crypto/sha256":             "sha256",
			"encoding/hex":              "hex",
			"encoding/json":             "json",
			"fmt":                       "fmt",
			"github.com/egoist/mygo":    "mygo",
			"github.com/egoist/mygo/ui": "ui",
			"image":                     "image",
			"io":                        "io",
			"net/http":                  "http",
			"os":                        "os",
			"path/filepath":             "filepath",
			"slices":                    "slices",
			"strconv":                   "strconv",
			"strings":                   "strings",
			"sync":                      "sync",
			"time":                      "time",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"Options": reflect.TypeOf((*q.Options)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{},
		Vars:       map[string]reflect.Value{},
		Funcs: map[string]reflect.Value{
			"Clear":     reflect.ValueOf(q.Clear),
			"Forget":    reflect.ValueOf(q.Forget),
			"Image":     reflect.ValueOf(q.Image),
			"Load":      reflect.ValueOf(q.Load),
			"Preload":   reflect.ValueOf(q.Preload),
			"SetClient": reflect.ValueOf(q.SetClient),
		},
		TypedConsts:   map[string]ixgo.TypedConst{},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

