Otonashi（音无）Windows 便携版使用说明
=======================================

压缩包内容
----------
  otonashi.exe          主程序（OneBot v11 正向/反向 WebSocket、插件、Web 控制面）
  go-render.exe         无头浏览器渲染服务（启动时自动探测本机 Edge / Chrome / Chromium）
  config.example.yaml   配置示例（字段说明齐全，可对照修改 config.yaml）
  README.txt            本说明
  LICENSE               许可证（MIT）

快速开始：解压 → 双击 otonashi.exe → 浏览器 6060 首次向导填 OneBot → 重启即用
------------------------------------------------------------------------------
1. 解压
   把压缩包解压到任意可写目录（建议路径不含空格与中文；不要在旧版本目录上覆盖，
   已有 config.yaml 与 data\ 目录时请先备份）。

2. 直接双击 otonashi.exe
   无需先手动双击 go-render.exe，也不需要手动编辑 config.yaml：
   - otonashi.exe 会自动生成最小可用配置 config.yaml（位于 otonashi.exe 同目录），
     默认启用本机回环 Web 控制面（127.0.0.1:6060）并自动生成随机登录令牌。
   - 首次启动会自动进入待配模式：正常启动 6060 控制面并跳过 OneBot 连接，
     同时在控制台打印一次性登录链接，并自动用默认浏览器打开
     http://127.0.0.1:6060/#code=... 进入首次向导页。
     如果浏览器没有自动打开，可复制控制台日志里的链接手动打开，或直接访问
     http://127.0.0.1:6060（登录令牌在 config.yaml 的 control.token 中）。
     如需临时禁止自动打开浏览器，可设置环境变量 OTONASHI_NO_BROWSER=1。
   - 当配置中的 render.url 指向本机回环地址（默认 http://127.0.0.1:8080）且同目录
     存在 go-render.exe 时，otonashi.exe 会自动在后台托管启动 go-render.exe；
     若本机已有外部 go-render 实例就绪则直接复用，不会重复启动。
     go-render.exe 会自动探测本机已安装的 Microsoft Edge、Google Chrome 或
     Chromium（包括系统自带 Edge），默认即可用本机 Edge 渲染卡片，无需手动配置
     浏览器路径；如果浏览器装在非默认位置，可设置环境变量 CHROMIUM_PATH 指向
     msedge.exe 或 chrome.exe。

3. 在浏览器 6060 首次向导中填写 OneBot
   向导页会自动读取当前配置。填写协议端（如 SnowLuma / NapCat 等 OneBot v11 实现）
   的正向 WebSocket 地址（默认 ws://127.0.0.1:3001/ ）、对应的 Access Token，
   确认渲染地址后点击保存。保存会把配置写回 config.yaml 并保留原有注释与其他字段。

4. 关闭窗口并重新双击 otonashi.exe 即用
   向导页保存后提示“配置已保存，请重启音无生效”。关闭 otonashi.exe 窗口（托管启动的
   go-render.exe 会随主程序一起回收），再次双击 otonashi.exe 即可连接协议端并在 QQ 中
   使用指令；需要图片卡片时，Otonashi 会把渲染请求发给 render.url（默认
   http://127.0.0.1:8080），由自动托管的 go-render.exe 用本机 Edge 无头渲染并返回图片。

日常使用
--------
  平时只需双击 otonashi.exe 即可，go-render.exe 会由主程序按需自动托管和回收；
  go-render 未启动或渲染失败时，命令会自动降级为纯文字回复，不会阻塞机器人运行。
  升级时保留同目录的 config.yaml 与 data\ 目录即可。

常见问题
--------
- 浏览器没有自动打开 http://127.0.0.1:6060 ：
  查看启动控制台日志中的「control setup link ready」一次性链接并手动打开；若端口被占用，
  可在 config.yaml 修改 control.listen 后重启。确认 config.yaml 中 control.enabled: true
  且 control.token 非空（也可用环境变量 OTONASHI_CONTROL_TOKEN 提供 token）。
- 卡片总是文字兜底：
  确认同目录存在 go-render.exe，且 config.yaml 的 render.url 指向机内地址；浏览器访问
  http://127.0.0.1:8080/healthz 应返回 200。若使用外部实例，可直接设置 render.url 指向它。
- 提示找不到 Chrome/Edge/Chromium：
  安装 Microsoft Edge 或 Google Chrome，或设置环境变量 CHROMIUM_PATH 指向浏览器可执行
  文件后重新启动。
- 配置文件与数据存放位置：
  config.yaml、data\plugin-state.sqlite 等均在 otonashi.exe 所在目录生成；升级时保留它们即可，
  不要公开分享你的 config.yaml、access_token 或 control.token。
- 安全提示：
  控制面与 OneBot 端口默认只监听 127.0.0.1，请勿直接暴露到公网；日志和截图中不要泄露 token。
