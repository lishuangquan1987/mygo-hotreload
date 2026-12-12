// export by github.com/goplus/ixgo/cmd/qexp

package chart

import (
	q "github.com/egoist/mygo/ui/chart"

	"go/constant"
	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "chart",
		Path: "github.com/egoist/mygo/ui/chart",
		Deps: map[string]string{
			"github.com/egoist/mygo/ui": "ui",
			"math":                      "math",
			"math/bits":                 "bits",
			"slices":                    "slices",
			"sort":                      "sort",
			"strconv":                   "strconv",
			"time":                      "time",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"Axes":        reflect.TypeOf((*q.Axes)(nil)).Elem(),
			"Band":        reflect.TypeOf((*q.Band)(nil)).Elem(),
			"Curve":       reflect.TypeOf((*q.Curve)(nil)).Elem(),
			"Linear":      reflect.TypeOf((*q.Linear)(nil)).Elem(),
			"Log":         reflect.TypeOf((*q.Log)(nil)).Elem(),
			"MinMaxIndex": reflect.TypeOf((*q.MinMaxIndex)(nil)).Elem(),
			"Segment":     reflect.TypeOf((*q.Segment)(nil)).Elem(),
			"Side":        reflect.TypeOf((*q.Side)(nil)).Elem(),
			"Slice":       reflect.TypeOf((*q.Slice)(nil)).Elem(),
			"Span":        reflect.TypeOf((*q.Span)(nil)).Elem(),
			"Stacking":    reflect.TypeOf((*q.Stacking)(nil)).Elem(),
			"SymLog":      reflect.TypeOf((*q.SymLog)(nil)).Elem(),
			"Tick":        reflect.TypeOf((*q.Tick)(nil)).Elem(),
			"Time":        reflect.TypeOf((*q.Time)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{},
		Vars:       map[string]reflect.Value{},
		Funcs: map[string]reflect.Value{
			"Anchor":    reflect.ValueOf(q.Anchor),
			"Area":      reflect.ValueOf(q.Area),
			"Extent":    reflect.ValueOf(q.Extent),
			"Line":      reflect.ValueOf(q.Line),
			"LineInto":  reflect.ValueOf(q.LineInto),
			"MinMax":    reflect.ValueOf(q.MinMax),
			"Nearest":   reflect.ValueOf(q.Nearest),
			"NewBand":   reflect.ValueOf(q.NewBand),
			"NewLinear": reflect.ValueOf(q.NewLinear),
			"NewLog":    reflect.ValueOf(q.NewLog),
			"NewSymLog": reflect.ValueOf(q.NewSymLog),
			"NewTime":   reflect.ValueOf(q.NewTime),
			"Pie":       reflect.ValueOf(q.Pie),
			"Plot":      reflect.ValueOf(q.Plot),
			"Point":     reflect.ValueOf(q.Point),
			"Polar":     reflect.ValueOf(q.Polar),
			"Rect":      reflect.ValueOf(q.Rect),
			"RuleX":     reflect.ValueOf(q.RuleX),
			"RuleY":     reflect.ValueOf(q.RuleY),
			"Sector":    reflect.ValueOf(q.Sector),
			"Select":    reflect.ValueOf(q.Select),
			"SliceAt":   reflect.ValueOf(q.SliceAt),
			"Stack":     reflect.ValueOf(q.Stack),
			"X":         reflect.ValueOf(q.X),
			"Y":         reflect.ValueOf(q.Y),
		},
		TypedConsts: map[string]ixgo.TypedConst{
			"Bottom":          {Typ: reflect.TypeOf(q.Bottom), Value: constant.MakeInt64(int64(q.Bottom))},
			"CurveLinear":     {Typ: reflect.TypeOf(q.CurveLinear), Value: constant.MakeInt64(int64(q.CurveLinear))},
			"CurveMonotone":   {Typ: reflect.TypeOf(q.CurveMonotone), Value: constant.MakeInt64(int64(q.CurveMonotone))},
			"CurveStep":       {Typ: reflect.TypeOf(q.CurveStep), Value: constant.MakeInt64(int64(q.CurveStep))},
			"CurveStepAfter":  {Typ: reflect.TypeOf(q.CurveStepAfter), Value: constant.MakeInt64(int64(q.CurveStepAfter))},
			"CurveStepBefore": {Typ: reflect.TypeOf(q.CurveStepBefore), Value: constant.MakeInt64(int64(q.CurveStepBefore))},
			"Left":            {Typ: reflect.TypeOf(q.Left), Value: constant.MakeInt64(int64(q.Left))},
			"Right":           {Typ: reflect.TypeOf(q.Right), Value: constant.MakeInt64(int64(q.Right))},
			"StackCenter":     {Typ: reflect.TypeOf(q.StackCenter), Value: constant.MakeInt64(int64(q.StackCenter))},
			"StackNormalized": {Typ: reflect.TypeOf(q.StackNormalized), Value: constant.MakeInt64(int64(q.StackNormalized))},
			"StackStandard":   {Typ: reflect.TypeOf(q.StackStandard), Value: constant.MakeInt64(int64(q.StackStandard))},
			"Top":             {Typ: reflect.TypeOf(q.Top), Value: constant.MakeInt64(int64(q.Top))},
		},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

