// export by github.com/goplus/ixgo/cmd/qexp

package parser

import (
	q "github.com/egoist/mygo/ui/markdown/parser"

	"go/constant"
	"reflect"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "parser",
		Path: "github.com/egoist/mygo/ui/markdown/parser",
		Deps: map[string]string{
			"html":         "html",
			"iter":         "iter",
			"slices":       "slices",
			"strconv":      "strconv",
			"strings":      "strings",
			"unicode":      "unicode",
			"unicode/utf8": "utf8",
			"unsafe":       "unsafe",
		},
		Interfaces: map[string]reflect.Type{},
		NamedTypes: map[string]reflect.Type{
			"Alert":      reflect.TypeOf((*q.Alert)(nil)).Elem(),
			"Align":      reflect.TypeOf((*q.Align)(nil)).Elem(),
			"Block":      reflect.TypeOf((*q.Block)(nil)).Elem(),
			"Document":   reflect.TypeOf((*q.Document)(nil)).Elem(),
			"Extensions": reflect.TypeOf((*q.Extensions)(nil)).Elem(),
			"Inline":     reflect.TypeOf((*q.Inline)(nil)).Elem(),
			"InlineKind": reflect.TypeOf((*q.InlineKind)(nil)).Elem(),
			"Kind":       reflect.TypeOf((*q.Kind)(nil)).Elem(),
			"Task":       reflect.TypeOf((*q.Task)(nil)).Elem(),
		},
		AliasTypes: map[string]reflect.Type{},
		Vars:       map[string]reflect.Value{},
		Funcs: map[string]reflect.Value{
			"Entity":         reflect.ValueOf(q.Entity),
			"New":            reflect.ValueOf(q.New),
			"NormalizeLabel": reflect.ValueOf(q.NormalizeLabel),
			"Parse":          reflect.ValueOf(q.Parse),
			"PlainText":      reflect.ValueOf(q.PlainText),
		},
		TypedConsts: map[string]ixgo.TypedConst{
			"AlertCaution":       {Typ: reflect.TypeOf(q.AlertCaution), Value: constant.MakeInt64(int64(q.AlertCaution))},
			"AlertImportant":     {Typ: reflect.TypeOf(q.AlertImportant), Value: constant.MakeInt64(int64(q.AlertImportant))},
			"AlertNote":          {Typ: reflect.TypeOf(q.AlertNote), Value: constant.MakeInt64(int64(q.AlertNote))},
			"AlertTip":           {Typ: reflect.TypeOf(q.AlertTip), Value: constant.MakeInt64(int64(q.AlertTip))},
			"AlertWarning":       {Typ: reflect.TypeOf(q.AlertWarning), Value: constant.MakeInt64(int64(q.AlertWarning))},
			"AlignCenter":        {Typ: reflect.TypeOf(q.AlignCenter), Value: constant.MakeInt64(int64(q.AlignCenter))},
			"AlignLeft":          {Typ: reflect.TypeOf(q.AlignLeft), Value: constant.MakeInt64(int64(q.AlignLeft))},
			"AlignNone":          {Typ: reflect.TypeOf(q.AlignNone), Value: constant.MakeInt64(int64(q.AlignNone))},
			"AlignRight":         {Typ: reflect.TypeOf(q.AlignRight), Value: constant.MakeInt64(int64(q.AlignRight))},
			"Checked":            {Typ: reflect.TypeOf(q.Checked), Value: constant.MakeInt64(int64(q.Checked))},
			"Code":               {Typ: reflect.TypeOf(q.Code), Value: constant.MakeInt64(int64(q.Code))},
			"CodeBlock":          {Typ: reflect.TypeOf(q.CodeBlock), Value: constant.MakeInt64(int64(q.CodeBlock))},
			"Default":            {Typ: reflect.TypeOf(q.Default), Value: constant.MakeInt64(int64(q.Default))},
			"Emphasis":           {Typ: reflect.TypeOf(q.Emphasis), Value: constant.MakeInt64(int64(q.Emphasis))},
			"ExtAlerts":          {Typ: reflect.TypeOf(q.ExtAlerts), Value: constant.MakeInt64(int64(q.ExtAlerts))},
			"ExtAutolinks":       {Typ: reflect.TypeOf(q.ExtAutolinks), Value: constant.MakeInt64(int64(q.ExtAutolinks))},
			"ExtDollarMath":      {Typ: reflect.TypeOf(q.ExtDollarMath), Value: constant.MakeInt64(int64(q.ExtDollarMath))},
			"ExtFootnotes":       {Typ: reflect.TypeOf(q.ExtFootnotes), Value: constant.MakeInt64(int64(q.ExtFootnotes))},
			"ExtFrontmatter":     {Typ: reflect.TypeOf(q.ExtFrontmatter), Value: constant.MakeInt64(int64(q.ExtFrontmatter))},
			"ExtMath":            {Typ: reflect.TypeOf(q.ExtMath), Value: constant.MakeInt64(int64(q.ExtMath))},
			"ExtMentions":        {Typ: reflect.TypeOf(q.ExtMentions), Value: constant.MakeInt64(int64(q.ExtMentions))},
			"ExtReferences":      {Typ: reflect.TypeOf(q.ExtReferences), Value: constant.MakeInt64(int64(q.ExtReferences))},
			"ExtStrikethrough":   {Typ: reflect.TypeOf(q.ExtStrikethrough), Value: constant.MakeInt64(int64(q.ExtStrikethrough))},
			"ExtTables":          {Typ: reflect.TypeOf(q.ExtTables), Value: constant.MakeInt64(int64(q.ExtTables))},
			"ExtTagFilter":       {Typ: reflect.TypeOf(q.ExtTagFilter), Value: constant.MakeInt64(int64(q.ExtTagFilter))},
			"ExtTaskLists":       {Typ: reflect.TypeOf(q.ExtTaskLists), Value: constant.MakeInt64(int64(q.ExtTaskLists))},
			"FootnoteDefinition": {Typ: reflect.TypeOf(q.FootnoteDefinition), Value: constant.MakeInt64(int64(q.FootnoteDefinition))},
			"FootnoteRef":        {Typ: reflect.TypeOf(q.FootnoteRef), Value: constant.MakeInt64(int64(q.FootnoteRef))},
			"Frontmatter":        {Typ: reflect.TypeOf(q.Frontmatter), Value: constant.MakeInt64(int64(q.Frontmatter))},
			"GFM":                {Typ: reflect.TypeOf(q.GFM), Value: constant.MakeInt64(int64(q.GFM))},
			"HTML":               {Typ: reflect.TypeOf(q.HTML), Value: constant.MakeInt64(int64(q.HTML))},
			"HTMLBlock":          {Typ: reflect.TypeOf(q.HTMLBlock), Value: constant.MakeInt64(int64(q.HTMLBlock))},
			"Heading":            {Typ: reflect.TypeOf(q.Heading), Value: constant.MakeInt64(int64(q.Heading))},
			"Image":              {Typ: reflect.TypeOf(q.Image), Value: constant.MakeInt64(int64(q.Image))},
			"Item":               {Typ: reflect.TypeOf(q.Item), Value: constant.MakeInt64(int64(q.Item))},
			"LineBreak":          {Typ: reflect.TypeOf(q.LineBreak), Value: constant.MakeInt64(int64(q.LineBreak))},
			"Link":               {Typ: reflect.TypeOf(q.Link), Value: constant.MakeInt64(int64(q.Link))},
			"List":               {Typ: reflect.TypeOf(q.List), Value: constant.MakeInt64(int64(q.List))},
			"Math":               {Typ: reflect.TypeOf(q.Math), Value: constant.MakeInt64(int64(q.Math))},
			"MathBlock":          {Typ: reflect.TypeOf(q.MathBlock), Value: constant.MakeInt64(int64(q.MathBlock))},
			"Mention":            {Typ: reflect.TypeOf(q.Mention), Value: constant.MakeInt64(int64(q.Mention))},
			"NoAlert":            {Typ: reflect.TypeOf(q.NoAlert), Value: constant.MakeInt64(int64(q.NoAlert))},
			"NoTask":             {Typ: reflect.TypeOf(q.NoTask), Value: constant.MakeInt64(int64(q.NoTask))},
			"Paragraph":          {Typ: reflect.TypeOf(q.Paragraph), Value: constant.MakeInt64(int64(q.Paragraph))},
			"Quote":              {Typ: reflect.TypeOf(q.Quote), Value: constant.MakeInt64(int64(q.Quote))},
			"Reference":          {Typ: reflect.TypeOf(q.Reference), Value: constant.MakeInt64(int64(q.Reference))},
			"Root":               {Typ: reflect.TypeOf(q.Root), Value: constant.MakeInt64(int64(q.Root))},
			"SoftBreak":          {Typ: reflect.TypeOf(q.SoftBreak), Value: constant.MakeInt64(int64(q.SoftBreak))},
			"Strikethrough":      {Typ: reflect.TypeOf(q.Strikethrough), Value: constant.MakeInt64(int64(q.Strikethrough))},
			"Strong":             {Typ: reflect.TypeOf(q.Strong), Value: constant.MakeInt64(int64(q.Strong))},
			"Table":              {Typ: reflect.TypeOf(q.Table), Value: constant.MakeInt64(int64(q.Table))},
			"TableCell":          {Typ: reflect.TypeOf(q.TableCell), Value: constant.MakeInt64(int64(q.TableCell))},
			"TableRow":           {Typ: reflect.TypeOf(q.TableRow), Value: constant.MakeInt64(int64(q.TableRow))},
			"Text":               {Typ: reflect.TypeOf(q.Text), Value: constant.MakeInt64(int64(q.Text))},
			"ThematicBreak":      {Typ: reflect.TypeOf(q.ThematicBreak), Value: constant.MakeInt64(int64(q.ThematicBreak))},
			"Unchecked":          {Typ: reflect.TypeOf(q.Unchecked), Value: constant.MakeInt64(int64(q.Unchecked))},
		},
		UntypedConsts: map[string]ixgo.UntypedConst{},
	})
}

