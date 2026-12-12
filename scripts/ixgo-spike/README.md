# ixgo spike：解释 view + 原生 ui/ant

这个目录是为了回答一个问题：**能不能只解释 view 的那点代码，让 ui/ant 保持编译态，从而把“改一行 → 看到新界面”压到 100 ms 级，且像素与编译版完全一致？**

答案：**机制成立，但被泛型挡住了**。下面是可复现的步骤和实测数字。

## 结论摘要

| 场景 | 结果 |
|---|---|
| 5 行 view（无泛型 API） | 装载 + 渲染 **86–157 ms**；与编译版同图 **逐字节相同**（sha1 一致） |
| 真实 gallery 的 View | 装载 7.0 s 后失败：`undefined: ui.Local` |
| 连 ui 一起解释（不绑原生） | 32.2 s 后 ixgo 内部 SSA 报错 |

根因：`ui.Local[T]` 这类**泛型函数无法从原生包导出**（qexp 打印 `skip typeparam`），而 app 的视图代码里有 **296 处** `ui.Local(` 调用。

详见 `docs/ixgo-engine.md`。

## 复现步骤

```bash
# 1) 一个临时模块，同时依赖 ixgo、mygo 和目标项目
mkdir spike && cd spike
go mod init spike
go get github.com/goplus/ixgo@v1.2.11 github.com/egoist/mygo@v0.11.1
go mod edit -require=github.com/lishuangquan1987/mygo-antdesign@v0.0.0 \
            -replace=github.com/lishuangquan1987/mygo-antdesign=$PWD/../../mygo-antdesign

# 2) 生成原生包绑定（ui、ant、ui 的各子包…；每个 15–25 s，一次性）
bash scripts/ixgo-spike/gen-bindings.sh

# 3) 在 main.go 里 blank-import 生成的目录，然后跑
go run . 3
```

`view.go.txt` 是被解释的脚本——它自己调 `ui.NewTester(view, w, h)` 并写 PNG。把里面的 view 从 `ui.Text(c, label)` 换成 `app.NewGallery().View`，就是“真实 view”的实验（会撞上泛型墙）。

两个必须的细节，少一个都跑不起来：

1. `_ "github.com/goplus/ixgo/pkg"` —— 整个标准库的原生绑定表（否则 `internal/bytealg`、`sync/atomic` 会 “missing function body”）；
2. `_ "github.com/goplus/reflectx/icall/icall2048"` —— 方法桩默认只有 512 个，这个项目要 513+。

## 为什么它值得保留

即使现在还不能用于真实项目，这个 spike 固定了两条**已验证**的事实：

- **速度**：解释 view + 原生渲染 = 100 ms 级，不是 5 秒；
- **保真**：只要 ui 是原生的，出图与编译版**逐字节相同**。

也就是说，剩下的不是“能不能快”，而是“怎么把泛型跨过边界”。这个问题有明确解法（见 `docs/ixgo-engine.md` 的单态化 shim 生成器），不需要重新论证。

## 注意

这是**独立模块**（自带 `go.mod`），所以仓库根的 `go build ./...` 不会编译它。首次使用先在本目录跑一次 `go mod tidy`（会把 ixgo、mygo 及其依赖写进 `go.sum`）。
