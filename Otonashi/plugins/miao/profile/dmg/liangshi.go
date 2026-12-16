package dmg

import (
	"encoding/json"
	"fmt"
	"os"
	stdpath "path"
	"path/filepath"
	"strings"

	"github.com/nianyuechan/otonashi/Otonashi/plugins/miao/profile/jsmini"
	"gopkg.in/yaml.v3"
)

const (
	liangshiCalcDir         = "liangshi-calc"
	liangshiMemFileMaxBytes = 2 << 20
)

// liangshiLoader evaluates a restricted subset of the external liangshi-calc
// module graph. It never writes to the resource root on disk and confines all
// module/file access inside plugins/liangshi-calc and plugins/miao-plugin.
type liangshiLoader struct {
	resourceRoot     string
	base             string
	resolvedBase     string
	miaoBase         string
	resolvedMiaoBase string
	componentsDir    string
	modules          map[string]map[string]any
	loading          map[string]bool
	config           map[string]*jsmini.Object
	pkgImports       map[string]string
	pkgLoaded        bool
	evalMemo         map[string]string
	memFiles         map[string][]byte
	memBytes         int
}

func runLiangshiScript(path, resourceRoot string) (*jsmini.Module, error) {
	base := filepath.Clean(filepath.Join(resourceRoot, "plugins", liangshiCalcDir))
	if abs, err := filepath.Abs(base); err == nil {
		base = abs
	}
	miaoBase := filepath.Clean(filepath.Join(resourceRoot, "plugins", "miao-plugin"))
	if abs, err := filepath.Abs(miaoBase); err == nil {
		miaoBase = abs
	}
	loader := &liangshiLoader{
		resourceRoot:     resourceRoot,
		base:             base,
		resolvedBase:     evalExistingSymlinks(base),
		miaoBase:         miaoBase,
		resolvedMiaoBase: evalExistingSymlinks(miaoBase),
		componentsDir:    filepath.Join(base, "components"),
		modules:          make(map[string]map[string]any),
		loading:          make(map[string]bool),
		config:           make(map[string]*jsmini.Object),
		evalMemo:         make(map[string]string),
		memFiles:         make(map[string][]byte),
	}
	if resolved, ok := loader.safePath(loader.componentsDir); ok {
		loader.componentsDir = resolved
	}
	exports, err := loader.module(path)
	if err != nil {
		return nil, err
	}
	return &jsmini.Module{Exports: exports}, nil
}

func loadLiangshiProgram(path string) (*jsmini.Program, error) {
	key := "liangshi\x00" + path
	if program, ok := cachedProgram(key); ok {
		return program, nil
	}
	data, err := readResourceFile(path)
	if err != nil {
		return nil, err
	}
	program, err := jsmini.Parse(string(data))
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	storeProgram(key, program)
	return program, nil
}

func (l *liangshiLoader) module(path string) (map[string]any, error) {
	path, ok := l.safePath(path)
	if !ok {
		return nil, fmt.Errorf("liangshi path escapes resource root")
	}
	if exports, ok := l.modules[path]; ok {
		return exports, nil
	}
	if l.loading[path] {
		return nil, fmt.Errorf("liangshi module cycle at %s", filepath.Base(path))
	}
	l.loading[path] = true
	defer delete(l.loading, path)
	program, err := loadLiangshiProgram(path)
	if err != nil {
		return nil, err
	}
	globals := map[string]any{
		"#liangshi": l.liangshiExports(),
		"Format":    formatFunctions(),
		"logger":    l.logger(),
		"process":   l.processObject(),
	}
	for _, spec := range program.ImportSpecs() {
		exports, err := l.resolve(path, spec)
		if err != nil {
			return nil, err
		}
		globals[spec] = exportsObject(exports)
	}
	evaluated, err := program.Run(globals)
	if err != nil {
		return nil, fmt.Errorf("evaluate %s: %w", filepath.Base(path), err)
	}
	l.modules[path] = evaluated.Exports
	return evaluated.Exports, nil
}

func (l *liangshiLoader) resolve(from, spec string) (map[string]any, error) {
	if spec == "#liangshi" {
		return l.liangshiExports(), nil
	}
	if spec == "node:fs" || spec == "fs" {
		return l.fsExports(), nil
	}
	if spec == "node:path" || spec == "path" {
		return l.pathExports(), nil
	}
	if strings.HasPrefix(spec, "node:") {
		return nil, fmt.Errorf("liangshi import %q is not available in the pure-Go sandbox", spec)
	}
	if strings.HasPrefix(spec, ".") {
		target := filepath.Join(filepath.Dir(from), filepath.FromSlash(spec))
		target, ok := l.safePath(target)
		if !ok {
			return nil, fmt.Errorf("liangshi import %q escapes resource root", spec)
		}
		return l.loadTarget(target)
	}
	if strings.HasPrefix(spec, "#") {
		alias, err := l.packageImport(spec)
		if err != nil {
			return nil, err
		}
		target := filepath.Join(l.base, filepath.FromSlash(alias))
		target, ok := l.safePath(target)
		if !ok {
			return nil, fmt.Errorf("liangshi alias %q escapes resource root", spec)
		}
		return l.loadTarget(target)
	}
	return nil, fmt.Errorf("liangshi import %q is not supported", spec)
}

func (l *liangshiLoader) loadTarget(target string) (map[string]any, error) {
	if virtual, handled := l.virtualModule(target); handled {
		return virtual, nil
	}
	if filepath.Base(target) == "FantasticalBlessings.js" {
		return map[string]any{"CurrentImaginarium": jsmini.NewNativeFunc("CurrentImaginarium", func(args []any) (any, error) {
			return jsmini.NewArray(), nil
		})}, nil
	}
	return l.module(target)
}

func (l *liangshiLoader) virtualModule(target string) (map[string]any, bool) {
	cleanTarget := filepath.Clean(target)
	switch cleanTarget {
	case filepath.Join(l.componentsDir, "index.js"):
		return l.liangshiExports(), true
	case filepath.Join(l.componentsDir, "LSconfig.js"):
		cfg := l.configObject()
		return map[string]any{"default": cfg, "LSconfig": cfg}, true
	case filepath.Join(l.componentsDir, "jsRecord.js"):
		noop := jsmini.NewNativeFunc("recordData", func(args []any) (any, error) { return nil, nil })
		return map[string]any{"recordData": noop, "default": noop}, true
	}
	return nil, false
}

func (l *liangshiLoader) safePath(path string) (string, bool) {
	return l.confineToRoot(path, l.base, l.base, l.resolvedBase)
}

func (l *liangshiLoader) safeResourcePath(raw string, write bool) (string, error) {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" || strings.ContainsRune(cleaned, 0) {
		return "", fmt.Errorf("liangshi resource path is empty")
	}
	candidate := filepath.FromSlash(cleaned)
	if target, ok := l.confineToRoot(candidate, l.resourceRoot, l.base, l.resolvedBase); ok {
		return target, nil
	}
	if !write {
		if target, ok := l.confineToRoot(candidate, l.resourceRoot, l.miaoBase, l.resolvedMiaoBase); ok {
			return target, nil
		}
	}
	return "", fmt.Errorf("liangshi path escapes allowed resource root")
}

func (l *liangshiLoader) confineToRoot(candidate, joinRoot, allowedAbs, resolvedAllowed string) (string, bool) {
	if !filepath.IsAbs(candidate) {
		candidate = filepath.Join(joinRoot, candidate)
	}
	targetAbs, err := filepath.Abs(filepath.Clean(candidate))
	if err != nil {
		return "", false
	}
	if !pathWithinBase(allowedAbs, targetAbs) {
		return "", false
	}
	resolvedTarget := l.evalSymlinksCached(targetAbs)
	if !pathWithinBase(resolvedAllowed, resolvedTarget) {
		return "", false
	}
	return targetAbs, true
}

func (l *liangshiLoader) evalSymlinksCached(absPath string) string {
	if resolved, ok := l.evalMemo[absPath]; ok {
		return resolved
	}
	parent := filepath.Dir(absPath)
	if parent == absPath {
		resolved := evalExistingSymlinks(absPath)
		l.evalMemo[absPath] = resolved
		return resolved
	}
	resolvedParent := l.evalSymlinksCached(parent)
	base := filepath.Base(absPath)
	joined := filepath.Join(resolvedParent, base)
	// Fast path avoids multi-level parent re-walks while still calling
	// filepath.EvalSymlinks whenever a segment is an actual symlink/reparse point
	// or uses a Windows 8.3 short alias (~).
	if strings.ContainsRune(base, '~') {
		joined = evalExistingSymlinks(joined)
	} else if info, err := os.Lstat(joined); err == nil && info.Mode()&os.ModeSymlink != 0 {
		joined = evalExistingSymlinks(joined)
	}
	l.evalMemo[absPath] = joined
	return joined
}

func pathWithinBase(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// evalExistingSymlinks resolves symlinks on target or, when the leaf does not
// exist yet (such as an in-memory overlay target), on its deepest existing
// ancestor so symlinked parent directories cannot bypass confinement.
func evalExistingSymlinks(absPath string) string {
	if resolved, err := filepath.EvalSymlinks(absPath); err == nil {
		return resolved
	}
	suffix := make([]string, 0, 4)
	cur := absPath
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return absPath
		}
		suffix = append(suffix, filepath.Base(cur))
		cur = parent
		if resolved, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(suffix) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, suffix[i])
			}
			return resolved
		}
	}
}

func (l *liangshiLoader) packageImport(spec string) (string, error) {
	if !l.pkgLoaded {
		data, err := readResourceFile(filepath.Join(l.base, "package.json"))
		if err != nil {
			return "", fmt.Errorf("read liangshi package imports: %w", err)
		}
		var pkg struct {
			Imports map[string]string `json:"imports"`
		}
		if err := json.Unmarshal(data, &pkg); err != nil {
			return "", fmt.Errorf("decode liangshi package imports: %w", err)
		}
		l.pkgImports = pkg.Imports
		l.pkgLoaded = true
	}
	target := l.pkgImports[spec]
	if target == "" {
		return "", fmt.Errorf("liangshi import alias %q is not declared", spec)
	}
	return target, nil
}

func (l *liangshiLoader) liangshiExports() map[string]any {
	format := formatFunctions()
	cfg := l.configObject()
	empty := jsmini.NewObject()
	return map[string]any{
		"Format":    format,
		"LSconfig":  cfg,
		"Cfg":       empty,
		"Common":    empty,
		"Data":      empty,
		"Loccupied": empty,
		"Version":   "pure-go",
	}
}

func (l *liangshiLoader) logger() *jsmini.Object {
	logger := jsmini.NewObject()
	for _, name := range []string{"mark", "info", "warn", "error", "debug"} {
		logger.Set(name, jsmini.NewNativeFunc(name, func(args []any) (any, error) { return nil, nil }))
	}
	return logger
}

func (l *liangshiLoader) processObject() *jsmini.Object {
	proc := jsmini.NewObject()
	proc.Set("cwd", jsmini.NewNativeFunc("process.cwd", func(args []any) (any, error) { return ".", nil }))
	return proc
}

func (l *liangshiLoader) pathExports() map[string]any {
	cleanJoin := func(name string) *jsmini.Function {
		return jsmini.NewNativeFunc(name, func(args []any) (any, error) {
			parts := make([]string, 0, len(args))
			for _, a := range args {
				s := filepath.ToSlash(stringValue(a))
				if s != "" {
					parts = append(parts, s)
				}
			}
			if len(parts) == 0 {
				return ".", nil
			}
			return stdpath.Clean(strings.Join(parts, "/")), nil
		})
	}
	dirname := jsmini.NewNativeFunc("path.dirname", func(args []any) (any, error) {
		return stdpath.Dir(filepath.ToSlash(stringValue(liangshiArg(args, 0, "")))), nil
	})
	basename := jsmini.NewNativeFunc("path.basename", func(args []any) (any, error) {
		return stdpath.Base(filepath.ToSlash(stringValue(liangshiArg(args, 0, "")))), nil
	})
	return map[string]any{
		"join":     cleanJoin("path.join"),
		"resolve":  cleanJoin("path.resolve"),
		"dirname":  dirname,
		"basename": basename,
	}
}

func (l *liangshiLoader) fsExports() map[string]any {
	existsSync := jsmini.NewNativeFunc("fs.existsSync", func(args []any) (any, error) {
		target, err := l.safeResourcePath(stringValue(liangshiArg(args, 0, "")), false)
		if err != nil {
			return false, nil
		}
		if _, ok := l.memFiles[target]; ok {
			return true, nil
		}
		_, err = os.Stat(target)
		return err == nil, nil
	})
	readFileSync := jsmini.NewNativeFunc("fs.readFileSync", func(args []any) (any, error) {
		target, err := l.safeResourcePath(stringValue(liangshiArg(args, 0, "")), false)
		if err != nil {
			return nil, err
		}
		if data, ok := l.memFiles[target]; ok {
			return string(data), nil
		}
		data, err := readResourceFile(target)
		if err != nil {
			return nil, err
		}
		return string(data), nil
	})
	writeFileSync := jsmini.NewNativeFunc("fs.writeFileSync", func(args []any) (any, error) {
		target, err := l.safeResourcePath(stringValue(liangshiArg(args, 0, "")), true)
		if err != nil {
			return nil, err
		}
		data := []byte(jsmini.ToString(liangshiArg(args, 1, "")))
		prev := len(l.memFiles[target])
		nextBytes := l.memBytes - prev + len(data)
		if nextBytes > liangshiMemFileMaxBytes {
			return nil, fmt.Errorf("liangshi in-memory file budget exceeded")
		}
		l.memFiles[target] = data
		l.memBytes = nextBytes
		return nil, nil
	})
	return map[string]any{
		"existsSync":    existsSync,
		"readFileSync":  readFileSync,
		"writeFileSync": writeFileSync,
	}
}

func (l *liangshiLoader) configObject() *jsmini.Object {
	cfg := jsmini.NewObject()
	cfg.Set("getConfig", jsmini.NewNativeFunc("LSconfig.getConfig", func(args []any) (any, error) {
		kind := stringValue(liangshiArg(args, 0, "user"))
		name := stringValue(liangshiArg(args, 1, "config"))
		return l.readConfig(kind, name), nil
	}))
	cfg.Set("writeData", jsmini.NewNativeFunc("LSconfig.writeData", func(args []any) (any, error) {
		return false, nil
	}))
	cfg.Set("preDownload", jsmini.NewObject())
	return cfg
}

func (l *liangshiLoader) readConfig(kind, name string) *jsmini.Object {
	path := filepath.Join(l.base, "config", name+".yaml")
	if kind == "def" || kind == "default" || kind == "system" {
		path = filepath.Join(l.base, "config", "system", name+".yaml")
	}
	path, ok := l.safePath(path)
	if !ok {
		return jsmini.NewObject()
	}
	if cached, ok := l.config[path]; ok {
		return cached
	}
	data, err := readResourceFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return jsmini.NewObject()
		}
		return jsmini.NewObject()
	}
	var raw map[string]any
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return jsmini.NewObject()
	}
	ret := yamlToJS(raw)
	l.config[path] = ret
	return ret
}

func yamlToJS(value any) *jsmini.Object {
	ret := jsmini.NewObject()
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			ret.Set(key, yamlValueToJS(item))
		}
	}
	return ret
}

func yamlValueToJS(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		obj := jsmini.NewObject()
		for key, item := range typed {
			obj.Set(key, yamlValueToJS(item))
		}
		return obj
	case map[any]any:
		obj := jsmini.NewObject()
		for key, item := range typed {
			obj.Set(stringValue(key), yamlValueToJS(item))
		}
		return obj
	case []any:
		items := make([]any, 0, len(typed))
		for _, item := range typed {
			items = append(items, yamlValueToJS(item))
		}
		return jsmini.NewArray(items...)
	case int:
		return float64(typed)
	case int8:
		return float64(typed)
	case int16:
		return float64(typed)
	case int32:
		return float64(typed)
	case int64:
		return float64(typed)
	case uint:
		return float64(typed)
	case uint64:
		return float64(typed)
	case float32:
		return float64(typed)
	default:
		return value
	}
}

func exportsObject(exports map[string]any) *jsmini.Object {
	obj := jsmini.NewObject()
	for key, value := range exports {
		obj.Set(key, value)
	}
	return obj
}

func liangshiArg(args []any, index int, fallback any) any {
	if index < len(args) {
		return args[index]
	}
	return fallback
}
