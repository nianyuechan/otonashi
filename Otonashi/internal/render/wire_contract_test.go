package render

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type structFieldSpec struct {
	Name    string
	Type    string
	JSONTag string
}

func parseStructSpecs(t *testing.T, path string) (map[string][]structFieldSpec, map[string]string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}

	structs := map[string][]structFieldSpec{}
	consts := map[string]string{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, spec := range gen.Specs {
			switch s := spec.(type) {
			case *ast.TypeSpec:
				st, ok := s.Type.(*ast.StructType)
				if !ok {
					continue
				}
				var fields []structFieldSpec
				for _, field := range st.Fields.List {
					var tagValue string
					if field.Tag != nil {
						raw, err := strconv.Unquote(field.Tag.Value)
						if err != nil {
							t.Fatalf("unquote tag on %s: %v", s.Name.Name, err)
						}
						tagValue = reflect.StructTag(raw).Get("json")
					}
					typeStr := exprString(field.Type)
					for _, name := range field.Names {
						fields = append(fields, structFieldSpec{
							Name:    name.Name,
							Type:    typeStr,
							JSONTag: tagValue,
						})
					}
				}
				structs[s.Name.Name] = fields
			case *ast.ValueSpec:
				if gen.Tok != token.CONST {
					continue
				}
				for i, name := range s.Names {
					if i >= len(s.Values) {
						continue
					}
					lit, ok := s.Values[i].(*ast.BasicLit)
					if !ok || lit.Kind != token.STRING {
						continue
					}
					val, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatalf("unquote const %s: %v", name.Name, err)
					}
					consts[name.Name] = val
				}
			}
		}
	}
	return structs, consts
}

func exprString(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return "*" + exprString(e.X)
	default:
		return ""
	}
}

func normalizeType(raw string, aliases map[string]string) string {
	if mapped, ok := aliases[raw]; ok {
		return mapped
	}
	return raw
}

func assertStructWireMatch(t *testing.T, clientName string, clientFields []structFieldSpec, serverName string, serverFields []structFieldSpec, aliases map[string]string) {
	t.Helper()
	if len(clientFields) == 0 || len(serverFields) == 0 {
		t.Fatalf("missing struct definition: client %s (%d fields), server %s (%d fields)", clientName, len(clientFields), serverName, len(serverFields))
	}
	if len(clientFields) != len(serverFields) {
		t.Fatalf("field count drift between client %s (%+v) and server %s (%+v)", clientName, clientFields, serverName, serverFields)
	}
	for i := range clientFields {
		cf := clientFields[i]
		sf := serverFields[i]
		ct := normalizeType(cf.Type, aliases)
		st := normalizeType(sf.Type, aliases)
		if cf.Name != sf.Name || ct != st || cf.JSONTag != sf.JSONTag || cf.JSONTag == "" {
			t.Fatalf("wire field drift at index %d: client %s.%s (%s json:%q) != server %s.%s (%s json:%q)",
				i, clientName, cf.Name, ct, cf.JSONTag, serverName, sf.Name, st, sf.JSONTag)
		}
	}
}

// TestRenderWireContractMatchesGoRenderAPI 双向比对 Otonashi 渲染客户端与
// go-render/pkg/render/api/types.go 的请求体、选项、错误响应结构及 WaitUntil
// 枚举常量，在不引入跨模块运行时依赖的前提下防止 HTTP 协议手工双写静默漂移。
func TestRenderWireContractMatchesGoRenderAPI(t *testing.T) {
	clientPath := "client.go"
	serverPath := filepath.Join("..", "..", "..", "go-render", "pkg", "render", "api", "types.go")

	clientStructs, _ := parseStructSpecs(t, clientPath)
	serverStructs, serverConsts := parseStructSpecs(t, serverPath)

	aliases := map[string]string{
		"RenderOptions": "Options",
		"*wireError":    "*Error",
	}

	assertStructWireMatch(t, "Request", clientStructs["Request"], "api.Request", serverStructs["Request"], aliases)
	assertStructWireMatch(t, "RenderOptions", clientStructs["RenderOptions"], "api.Options", serverStructs["Options"], aliases)
	assertStructWireMatch(t, "wireError", clientStructs["wireError"], "api.Error", serverStructs["Error"], aliases)
	assertStructWireMatch(t, "wireErrorResponse", clientStructs["wireErrorResponse"], "api.ErrorResponse", serverStructs["ErrorResponse"], aliases)

	client, err := NewClient(Options{URL: "http://127.0.0.1:8080"})
	if err != nil {
		t.Fatal(err)
	}

	var waitConsts int
	for name, val := range serverConsts {
		if !strings.HasPrefix(name, "Wait") {
			continue
		}
		waitConsts++
		req := Request{
			HTML:    "<p>ok</p>",
			Options: RenderOptions{WaitUntil: val},
		}
		if err := client.validateRequest(&req); err != nil {
			t.Fatalf("server constant %s=%q rejected by client validateRequest: %v", name, val, err)
		}
	}
	if waitConsts == 0 {
		t.Fatal("no Wait* constants discovered in go-render/pkg/render/api/types.go")
	}
}
