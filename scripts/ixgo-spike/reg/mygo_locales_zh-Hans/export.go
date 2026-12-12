// export by github.com/goplus/ixgo/cmd/qexp

package zhhans

import (
	_ "github.com/egoist/mygo/locales/zh-Hans"

	"github.com/goplus/ixgo"
)

func init() {
	ixgo.RegisterPackage(&ixgo.Package{
		Name: "zhhans",
		Path: "github.com/egoist/mygo/locales/zh-Hans",
		Deps: map[string]string{
			"embed":                                "embed",
			"github.com/egoist/mygo/internal/l10n": "l10n",
		},
	})
}

