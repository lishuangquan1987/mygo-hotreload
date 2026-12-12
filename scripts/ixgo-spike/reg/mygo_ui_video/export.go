// export by github.com/goplus/ixgo/cmd/qexp

package video

import (
	q "github.com/egoist/mygo/ui/video"

	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "video",
		Path: "github.com/egoist/mygo/ui/video",
		Deps: map[string]string{
			"errors": "errors",
			"fmt":    "fmt",
			"github.com/egoist/mygo/internal/gpu/d3d11/device": "device",
			"github.com/egoist/mygo/internal/media":            "media",
			"github.com/egoist/mygo/internal/scene":            "scene",
			"github.com/egoist/mygo/ui":                        "ui",
			"math":                                             "math",
			"path/filepath":                                    "filepath",
			"runtime":                                          "runtime",
			"sync":                                             "sync",
			"sync/atomic":                                      "atomic",
			"syscall":                                          "syscall",
			"time":                                             "time",
			"unsafe":                                           "unsafe",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{},
		AliasTypes: map[string]reflect.Type{},
		Vars: map[string]reflect.Value{
			"ErrUnsupported": reflect.ValueOf(&q.ErrUnsupported),
		},
		Funcs: map[string]reflect.Value{
			"Open":     reflect.ValueOf(q.Open),
			"OpenData": reflect.ValueOf(q.OpenData),
			"OpenURL":  reflect.ValueOf(q.OpenURL),
		},
		TypedConsts:   map[string]ixgo.TypedConst{},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

