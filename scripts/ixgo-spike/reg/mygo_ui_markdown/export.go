// export by github.com/goplus/ixgo/cmd/qexp

package markdown

import (
	q "github.com/egoist/mygo/ui/markdown"

	"go/constant"
	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "markdown",
		Path: "github.com/egoist/mygo/ui/markdown",
		Deps: map[string]string{
			"github.com/egoist/mygo/internal/l10n":      "l10n",
			"github.com/egoist/mygo/internal/text":      "text",
			"github.com/egoist/mygo/transfer":           "transfer",
			"github.com/egoist/mygo/ui":                 "ui",
			"github.com/egoist/mygo/ui/editor":          "editor",
			"github.com/egoist/mygo/ui/markdown/parser": "parser",
			"html":          "html",
			"math":          "math",
			"os":            "os",
			"path/filepath": "filepath",
			"slices":        "slices",
			"strings":       "strings",
			"sync":          "sync",
			"time":          "time",
			"unicode":       "unicode",
			"unicode/utf8":  "utf8",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"CodeBlockView": reflect.TypeOf((*q.CodeBlockView)(nil)).Elem(),
			"HeadingStyle":  reflect.TypeOf((*q.HeadingStyle)(nil)).Elem(),
			"InlineObject":  reflect.TypeOf((*q.InlineObject)(nil)).Elem(),
			"Options":       reflect.TypeOf((*q.Options)(nil)).Elem(),
			"Reveal":        reflect.TypeOf((*q.Reveal)(nil)).Elem(),
			"RevealUnit":    reflect.TypeOf((*q.RevealUnit)(nil)).Elem(),
			"Theme":         reflect.TypeOf((*q.Theme)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{
			"Color": reflect.TypeOf((*q.Color)(nil)).Elem(),
		},
		Vars: map[string]reflect.Value{
			"DefaultReveal": reflect.ValueOf(&q.DefaultReveal),
		},
		Funcs: map[string]reflect.Value{
			"DefaultCodeBlock": reflect.ValueOf(q.DefaultCodeBlock),
			"DefaultTheme":     reflect.ValueOf(q.DefaultTheme),
			"FileImages":       reflect.ValueOf(q.FileImages),
			"Revealed":         reflect.ValueOf(q.Revealed),
			"Slug":             reflect.ValueOf(q.Slug),
			"Stream":           reflect.ValueOf(q.Stream),
			"View":             reflect.ValueOf(q.View),
		},
		TypedConsts: map[string]ixgo.TypedConst{
			"AtOnce":      {Typ: reflect.TypeOf(q.AtOnce), Value: constant.MakeInt64(int64(q.AtOnce))},
			"ByCharacter": {Typ: reflect.TypeOf(q.ByCharacter), Value: constant.MakeInt64(int64(q.ByCharacter))},
			"ByLine":      {Typ: reflect.TypeOf(q.ByLine), Value: constant.MakeInt64(int64(q.ByLine))},
			"ByParagraph": {Typ: reflect.TypeOf(q.ByParagraph), Value: constant.MakeInt64(int64(q.ByParagraph))},
			"BySentence":  {Typ: reflect.TypeOf(q.BySentence), Value: constant.MakeInt64(int64(q.BySentence))},
			"ByWord":      {Typ: reflect.TypeOf(q.ByWord), Value: constant.MakeInt64(int64(q.ByWord))},
		},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

