// export by github.com/goplus/ixgo/cmd/qexp

package uishim

import (
	q "spike/uishim"

	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "uishim",
		Path: "spike/uishim",
		Deps: map[string]string{
			"github.com/egoist/mygo/ui":                      "ui",
			"github.com/egoist/mygo/ui/editor":               "editor",
			"github.com/egoist/mygo/ui/richtext":             "richtext",
			"github.com/lishuangquan1987/mygo-antdesign/ant": "ant",
			"time": "time",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{},
		AliasTypes: map[string]reflect.Type{
			"Alias01": reflect.TypeOf((*q.Alias01)(nil)).Elem(),
			"Alias02": reflect.TypeOf((*q.Alias02)(nil)).Elem(),
		},
		Vars: map[string]reflect.Value{},
		Funcs: map[string]reflect.Value{
			"Local01": reflect.ValueOf(q.Local01),
			"Local02": reflect.ValueOf(q.Local02),
			"Local03": reflect.ValueOf(q.Local03),
			"Local04": reflect.ValueOf(q.Local04),
			"Local05": reflect.ValueOf(q.Local05),
			"Local06": reflect.ValueOf(q.Local06),
			"Local07": reflect.ValueOf(q.Local07),
			"Local08": reflect.ValueOf(q.Local08),
			"Local09": reflect.ValueOf(q.Local09),
			"Local10": reflect.ValueOf(q.Local10),
			"Local11": reflect.ValueOf(q.Local11),
			"Local12": reflect.ValueOf(q.Local12),
			"Local13": reflect.ValueOf(q.Local13),
			"Local14": reflect.ValueOf(q.Local14),
			"Local15": reflect.ValueOf(q.Local15),
			"Local16": reflect.ValueOf(q.Local16),
			"Local17": reflect.ValueOf(q.Local17),
			"Local18": reflect.ValueOf(q.Local18),
			"Local19": reflect.ValueOf(q.Local19),
			"Local20": reflect.ValueOf(q.Local20),
		},
		TypedConsts:   map[string]ixgo.TypedConst{},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

