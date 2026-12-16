# 帮助卡插件封面

把授权素材按 `<PluginID>.<png|jpg|jpeg|webp|svg>` 放在本目录，重新构建后会作为
`logier.help` 的 32 px 条目封面使用。文件名必须与 `PluginID` 完全一致，例如：

- `rconsole.png`
- `memes.core.png`
- `logier.jrys.png`
- `deer.core.png`

没有对应文件的条目继续使用 `assets/help-icon.png` 精灵图。单文件上限 512 KiB，
栅格图必须可完整解码且单边不超过 2048 px。也可以不放在本目录，而是在
`plugins.settings["logier.help"].plugin_covers` 中写本地路径覆盖内嵌文件：

```yaml
plugins:
  settings:
    logier.help:
      plugin_covers:
        rconsole: data/covers/rconsole.png
```

V1 不支持 `http(s)` 远程封面。素材必须是自绘、生成或已获授权的，不得从
GPL-3.0 上游或 `mysy2/` 的 TRSS 插件复制。
