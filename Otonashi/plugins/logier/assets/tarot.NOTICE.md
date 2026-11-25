# tarot.json 上游数据归属与许可

本目录的 `tarot.json` 逐字节复制自 logier 原版插件，未改写内容：

- 上游仓库：`logier-plugin`（TRSS-Yunzai 插件，作者 logier）
- 上游文件：`plugins/logier-plugin/data/tarot.json`
- 本机静态源码位置：`mysy2/mysy2/home/SERVER2/TRSS_AllBot/TRSS-Yunzai/plugins/logier-plugin/data/tarot.json`
- SHA-256：`711167637582B280DEB40437F839ED734DA0D6A76544E7FB124D36B64B0320BD`（**本机 CRLF 工作副本**的哈希）
- 文件大小：98,786 字节
- 行尾：本机工作副本为 CRLF；`.gitattributes`/`core.autocrlf` 使 Git index 以 LF 保存（`git ls-files --eol` 预期 `i/lf w/crlf`，与 `suangua.json` 相同）。因此按 index/LF 检出的副本大小与 SHA-256 会不同，不能把上面的哈希当作跨平台内容哈希。
- 内容：78 张牌的 `name_cn` / `name_en` / `type` / `meaning.up` / `meaning.down` / `info.description` / `info.reverseDescription` 等静态字段；其中 `formations` 表未被原版 `apps/Tarot.js` 使用，本 Go 切片也未使用。

这些牌名、牌义与描述属于上游静态数据，不是 Otonashi 的原创内容。Go 侧只做了加载校验、按 ID 排序、正逆位选择、换行归一化与 HTML 转义展示；没有改写释义文本。

上游 `LICENSE`（`plugins/logier-plugin/LICENSE`）为 MIT：

```text
MIT License

Copyright (c) 2024 logier

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

未迁移的上游素材：`apps/Tarot.js` 的 Gitee 远程牌面图、Puppeteer 截图模板、远程 HarmonyOS 字体、`resources/nijitarot` 的 22 张 webp（未核验图像内容，本轮未作为牌面素材），以及 GPT 解读路径。详见 `docs/logier-source-comparison-2026-11-16.md`。
