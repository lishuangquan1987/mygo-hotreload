// export by github.com/goplus/ixgo/cmd/qexp

package transfer

import (
	q "github.com/egoist/mygo/transfer"

	"go/constant"
	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "transfer",
		Path: "github.com/egoist/mygo/transfer",
		Deps: map[string]string{
			"bytes":         "bytes",
			"errors":        "errors",
			"fmt":           "fmt",
			"image":         "image",
			"net/url":       "url",
			"path/filepath": "filepath",
			"slices":        "slices",
			"strings":       "strings",
			"sync":          "sync",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"Data":           reflect.TypeOf((*q.Data)(nil)).Elem(),
			"DragOptions":    reflect.TypeOf((*q.DragOptions)(nil)).Elem(),
			"Drop":           reflect.TypeOf((*q.Drop)(nil)).Elem(),
			"DropOptions":    reflect.TypeOf((*q.DropOptions)(nil)).Elem(),
			"Format":         reflect.TypeOf((*q.Format)(nil)).Elem(),
			"Item":           reflect.TypeOf((*q.Item)(nil)).Elem(),
			"Offer":          reflect.TypeOf((*q.Offer)(nil)).Elem(),
			"Operation":      reflect.TypeOf((*q.Operation)(nil)).Elem(),
			"Representation": reflect.TypeOf((*q.Representation)(nil)).Elem(),
			"Result":         reflect.TypeOf((*q.Result)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{},
		Vars: map[string]reflect.Value{
			"ErrFormat":        reflect.ValueOf(&q.ErrFormat),
			"ErrProviderPanic": reflect.ValueOf(&q.ErrProviderPanic),
		},
		Funcs: map[string]reflect.Value{
			"Bytes":           reflect.ValueOf(q.Bytes),
			"FileData":        reflect.ValueOf(q.FileData),
			"Lazy":            reflect.ValueOf(q.Lazy),
			"Negotiate":       reflect.ValueOf(q.Negotiate),
			"New":             reflect.ValueOf(q.New),
			"NewItem":         reflect.ValueOf(q.NewItem),
			"PreferredFormat": reflect.ValueOf(q.PreferredFormat),
			"TextData":        reflect.ValueOf(q.TextData),
			"URLData":         reflect.ValueOf(q.URLData),
		},
		TypedConsts: map[string]ixgo.TypedConst{
			"Copy":     {Typ: reflect.TypeOf(q.Copy), Value: constant.MakeInt64(int64(q.Copy))},
			"FileList": {Typ: reflect.TypeOf(q.FileList), Value: constant.MakeString(string(q.FileList))},
			"HTML":     {Typ: reflect.TypeOf(q.HTML), Value: constant.MakeString(string(q.HTML))},
			"Markdown": {Typ: reflect.TypeOf(q.Markdown), Value: constant.MakeString(string(q.Markdown))},
			"Move":     {Typ: reflect.TypeOf(q.Move), Value: constant.MakeInt64(int64(q.Move))},
			"None":     {Typ: reflect.TypeOf(q.None), Value: constant.MakeInt64(int64(q.None))},
			"PNG":      {Typ: reflect.TypeOf(q.PNG), Value: constant.MakeString(string(q.PNG))},
			"Text":     {Typ: reflect.TypeOf(q.Text), Value: constant.MakeString(string(q.Text))},
			"URIList":  {Typ: reflect.TypeOf(q.URIList), Value: constant.MakeString(string(q.URIList))},
		},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

