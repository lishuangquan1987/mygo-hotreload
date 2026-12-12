// export by github.com/goplus/ixgo/cmd/qexp

package richtext

import (
	q "github.com/egoist/mygo/ui/richtext"

	"go/constant"
	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "richtext",
		Path: "github.com/egoist/mygo/ui/richtext",
		Deps: map[string]string{
			"bytes":                                "bytes",
			"crypto/rand":                          "rand",
			"encoding/base64":                      "base64",
			"encoding/json":                        "json",
			"fmt":                                  "fmt",
			"github.com/egoist/mygo/internal/l10n": "l10n",
			"github.com/egoist/mygo/internal/platform":  "platform",
			"github.com/egoist/mygo/internal/rope":      "rope",
			"github.com/egoist/mygo/internal/text":      "text",
			"github.com/egoist/mygo/transfer":           "transfer",
			"github.com/egoist/mygo/ui":                 "ui",
			"github.com/egoist/mygo/ui/markdown/parser": "parser",
			"golang.org/x/net/html":                     "html",
			"golang.org/x/net/html/atom":                "atom",
			"html":                                      "html",
			"image":                                     "image",
			"iter":                                      "iter",
			"math/bits":                                 "bits",
			"slices":                                    "slices",
			"strconv":                                   "strconv",
			"strings":                                   "strings",
			"sync":                                      "sync",
			"sync/atomic":                               "atomic",
			"time":                                      "time",
			"unicode":                                   "unicode",
			"unicode/utf16":                             "utf16",
			"unicode/utf8":                              "utf8",
			"unsafe":                                    "unsafe",
			"weak":                                      "weak",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"Attachment":     reflect.TypeOf((*q.Attachment)(nil)).Elem(),
			"Attributes":     reflect.TypeOf((*q.Attributes)(nil)).Elem(),
			"Document":       reflect.TypeOf((*q.Document)(nil)).Elem(),
			"Edit":           reflect.TypeOf((*q.Edit)(nil)).Elem(),
			"EditorOptions":  reflect.TypeOf((*q.EditorOptions)(nil)).Elem(),
			"FormatState":    reflect.TypeOf((*q.FormatState)(nil)).Elem(),
			"Formatting":     reflect.TypeOf((*q.Formatting)(nil)).Elem(),
			"HeadingStyle":   reflect.TypeOf((*q.HeadingStyle)(nil)).Elem(),
			"ListKind":       reflect.TypeOf((*q.ListKind)(nil)).Elem(),
			"Paragraph":      reflect.TypeOf((*q.Paragraph)(nil)).Elem(),
			"ParagraphBox":   reflect.TypeOf((*q.ParagraphBox)(nil)).Elem(),
			"ParagraphStyle": reflect.TypeOf((*q.ParagraphStyle)(nil)).Elem(),
			"Run":            reflect.TypeOf((*q.Run)(nil)).Elem(),
			"TableRow":       reflect.TypeOf((*q.TableRow)(nil)).Elem(),
			"Text":           reflect.TypeOf((*q.Text)(nil)).Elem(),
			"Theme":          reflect.TypeOf((*q.Theme)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{},
		Vars:       map[string]reflect.Value{},
		Funcs: map[string]reflect.Value{
			"DefaultTheme":  reflect.ValueOf(q.DefaultTheme),
			"Editor":        reflect.ValueOf(q.Editor),
			"EditorBase":    reflect.ValueOf(q.EditorBase),
			"NewDocument":   reflect.ValueOf(q.NewDocument),
			"NewText":       reflect.ValueOf(q.NewText),
			"ParseHTML":     reflect.ValueOf(q.ParseHTML),
			"ParseMarkdown": reflect.ValueOf(q.ParseMarkdown),
			"ParseRTF":      reflect.ValueOf(q.ParseRTF),
			"TextOf":        reflect.ValueOf(q.TextOf),
		},
		TypedConsts: map[string]ixgo.TypedConst{
			"BodyRow":     {Typ: reflect.TypeOf(q.BodyRow), Value: constant.MakeInt64(int64(q.BodyRow))},
			"Bullets":     {Typ: reflect.TypeOf(q.Bullets), Value: constant.MakeInt64(int64(q.Bullets))},
			"Format":      {Typ: reflect.TypeOf(q.Format), Value: constant.MakeString(string(q.Format))},
			"FormatMixed": {Typ: reflect.TypeOf(q.FormatMixed), Value: constant.MakeInt64(int64(q.FormatMixed))},
			"FormatOff":   {Typ: reflect.TypeOf(q.FormatOff), Value: constant.MakeInt64(int64(q.FormatOff))},
			"FormatOn":    {Typ: reflect.TypeOf(q.FormatOn), Value: constant.MakeInt64(int64(q.FormatOn))},
			"HeaderRow":   {Typ: reflect.TypeOf(q.HeaderRow), Value: constant.MakeInt64(int64(q.HeaderRow))},
			"NoList":      {Typ: reflect.TypeOf(q.NoList), Value: constant.MakeInt64(int64(q.NoList))},
			"NoRow":       {Typ: reflect.TypeOf(q.NoRow), Value: constant.MakeInt64(int64(q.NoRow))},
			"Numbers":     {Typ: reflect.TypeOf(q.Numbers), Value: constant.MakeInt64(int64(q.Numbers))},
			"RTF":         {Typ: reflect.TypeOf(q.RTF), Value: constant.MakeString(string(q.RTF))},
			"Tasks":       {Typ: reflect.TypeOf(q.Tasks), Value: constant.MakeInt64(int64(q.Tasks))},
		},
		UntypedConsts: map[string]ixgo.UntypedConst{
			"CellLineBreak":     {Typ: "untyped rune", Value: constant.MakeInt64(int64(q.CellLineBreak))},
			"CellSeparator":     {Typ: "untyped rune", Value: constant.MakeInt64(int64(q.CellSeparator))},
			"ObjectReplacement": {Typ: "untyped rune", Value: constant.MakeInt64(int64(q.ObjectReplacement))},
		},
	})
}

