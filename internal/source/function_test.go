package source

import (
	"strings"
	"testing"
)

func TestEnclosing(t *testing.T) {
	for _, c := range []struct{ name, ext, code, want string }{
		{"py method", ".py", "class A:\n    def load(self):\n        x = 1\n        TARGET()\n", "load"},
		{"py nested", ".py", "def outer():\n    def inner():\n        TARGET()\n", "inner"},
		{"py after nested", ".py", "def outer():\n    def inner():\n        pass\n    TARGET()\n", "outer"},
		{"py long signature", ".py", "def outer(\n    a,\n    b,\n):\n    TARGET()\n", "outer"},
		{"py top level", ".py", "def outer():\n    pass\n\nTARGET()\n", ""},
		{"py class body", ".py", "class A:\n    x = TARGET()\n", ""},
		{"go method", ".go", "func (s *S) Load() {\n\tTARGET()\n}\n", "Load"},
		{"go nested", ".go", "func Outer() {\n\tinner := func() {\n\t\tTARGET()\n\t}\n}\n", "inner"},
		{"go long signature", ".go", "func Outer(\n\ta int,\n\tb int,\n) error {\n\tTARGET()\n}\n", "Outer"},
		{"go top level", ".go", "func Before() {\n\tx()\n}\n\nvar y = TARGET()\n", ""},
		{"go top level, first", ".go", "package a\n\nvar y = TARGET()\n", ""},
		{"go var block", ".go", "func Before() {\n\tx()\n}\n\nvar (\n\ty = TARGET()\n)\n", ""},
		{"go after one-line func", ".go", "func Before() { x() }\n\nvar y = TARGET()\n", ""},
		{"go one-line func itself", ".go", "func Before() { TARGET() }\n", "Before"},
		{"go after type", ".go", "func Before() {\n\tx()\n}\n\ntype T struct {\n\ta int\n}\n\nvar y = TARGET()\n", ""},
		{"go func literal at top", ".go", "var handler = func() {\n\tTARGET()\n}\n", "handler"},
		{"go raw string", ".go", "func Outer() {\n\tq := `\nSELECT 1\n`\n\tTARGET()\n}\n", "Outer"},
		{"ts method", ".ts", "class A {\n  async load(id: string): Promise<void> {\n    TARGET();\n  }\n}\n", "load"},
		{"ts nested", ".ts", "function outer() {\n  const inner = () => {\n    TARGET();\n  };\n}\n", "inner"},
		{"ts long signature", ".ts", "export async function outer(\n  a: string,\n  b: string,\n): Promise<void> {\n  TARGET();\n}\n", "outer"},
		{"ts top level", ".ts", "function outer() {\n  x();\n}\n\nTARGET();\n", ""},
		{"js top level block", ".js", "function outer() {\n  x();\n}\n\nif (a) {\n  TARGET();\n}\n", ""},
		{"java method", ".java", "class A {\n    public Order load(String id) {\n        TARGET();\n    }\n}\n", "load"},
		{"java long signature", ".java", "class A {\n    public Order load(\n        String id,\n        String b\n    ) {\n        TARGET();\n    }\n}\n", "load"},
		{"java field", ".java", "class A {\n    void before() {\n        x();\n    }\n    private X y = TARGET();\n}\n", ""},
		{"cs method", ".cs", "class A\n{\n    public async Task<Order> Load(string id)\n    {\n        TARGET();\n    }\n}\n", "Load"},
		{"cs nested", ".cs", "class A\n{\n    public void Outer()\n    {\n        void Inner()\n        {\n            TARGET();\n        }\n    }\n}\n", "Inner"},
		{"ruby", ".rb", "def outer\n  TARGET()\nend\n", ""},
	} {
		lines := strings.Split(c.code, "\n")
		for i, l := range lines {
			if strings.Contains(l, "TARGET") {
				if got, _ := enclosing(lines, i, c.ext); got != c.want {
					t.Errorf("%-22s got %q, want %q", c.name, got, c.want)
				}
			}
		}
	}
}
