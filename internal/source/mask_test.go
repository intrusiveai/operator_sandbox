//go:build linux || darwin

package source

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

func maskedText(t *testing.T, name, text string) (string, []Masked) {
	t.Helper()
	if _, err := loadRules(); err != nil {
		t.Fatal(err)
	}
	m := &masker{numbers: map[string]int{}, known: map[string]string{}}
	list := secrets(name, text)
	m.learn(text, list)
	return m.apply(text, list)
}

// Every value here is invented.
func TestSecretsAreMasked(t *testing.T) {
	key := "MIIEpAIBAAKCAQEA7bq0c1Yy3vXhY0m2o\nQ9d8fJk3LmNzP4rS5tU6vW7xY8zA1bC2dE3fG4h\n"
	for _, c := range []struct{ file, text, secret, kind string }{
		{"a.py", `password = "hunter2"`, "hunter2", "password"},
		{"a.py", `password: str = 'hunter2'`, "hunter2", "password"},
		{"a.py", `connect(host="db", password="hunter2")`, "hunter2", "password"},
		{"a.py", `config = {"db_password": "hunter2"}`, "hunter2", "password"},
		{"a.py", `os.getenv("DB_PASSWORD", "hunter2")`, "hunter2", "password"},
		{"a.py", `if password == "hunter2":`, "hunter2", "password"},
		{"a.ts", "const dbPassword = `hunter2`;", "hunter2", "password"},
		{"a.go", `adminPwd := "hunter2"`, "hunter2", "password"},
		{"A.java", `private static final String PASSWORD = "hunter2";`, "hunter2", "password"},
		{"A.java", `props.setProperty("db.password", "hunter2");`, "hunter2", "password"},
		{"A.cs", `var c = "Server=db;User Id=app;Password=hunter2;";`, "hunter2", "password"},
		{"a.py", `dsn = "host=db user=app password=hunter2"`, "hunter2", "password"},
		{"a.py", `api_key = "k3y-9f8e7d6c5b"`, "k3y-9f8e7d6c5b", "credential"},
		{"a.js", `const clientSecret = "9f8e7d6c5b4a";`, "9f8e7d6c5b4a", "credential"},
		{"a.py", `url = "postgresql://app:hunter2@db:5432/x"`, "hunter2", "url-password"},
		{".env.example", "DB_PASSWORD=hunter2\n", "hunter2", "password"},
		{"compose.yaml", "    POSTGRES_PASSWORD: hunter2  # local only\n", "hunter2", "password"},
		{"compose.yaml", "      - POSTGRES_PASSWORD=hunter2\n", "hunter2", "password"},
		{"deploy.yml", "- name: DB_PASSWORD\n  value: hunter2\n", "hunter2", "password"},
		{"start.sh", `export PASS="${DB_PASSWORD:-hunter2}"`, "hunter2", "password"},
		{"Dockerfile", "ENV DB_PASSWORD=hunter2\n", "hunter2", "password"},
		{"settings.xml", "<password>hunter2</password>", "hunter2", "password"},
		{"web.config", `<add key="DbPassword" value="hunter2"/>`, "hunter2", "password"},
		{"a.py", `x = "` + accessKey + `"`, accessKey, "aws-access-token"},
		{"key.pem", "-----BEGIN RSA PRIVATE KEY-----\n" + key + "-----END RSA PRIVATE KEY-----\n", "MIIEpAIBAAKCAQEA7bq0c1Yy3vXhY0m2o", "private-key"},
		{"a.py", `k = """-----BEGIN PRIVATE KEY-----` + "\n" + key, "Q9d8fJk3LmNzP4rS5tU6vW7xY8zA1bC2dE3fG4h", "private-key"},
	} {
		text, places := maskedText(t, c.file, c.text)
		if strings.Contains(text, c.secret) || !strings.Contains(text, "[MASKED:"+c.kind+":1]") || len(places) != 1 {
			t.Errorf("%s: %q became %q %v", c.file, c.text, text, places)
		}
		if strings.Count(text, "\n") != strings.Count(c.text, "\n") {
			t.Errorf("%q changed the line numbers", c.text)
		}
	}
}

// Blueprints and cryptography reviews depend on these.
func TestOrdinaryCodeIsUnchanged(t *testing.T) {
	for file, text := range map[string]string{
		"a.py": `signature = inspect.signature(function)
password = os.environ["DB_PASSWORD"]
password = os.getenv("DB_PASSWORD")
password: str
password = None
password = settings.password
password = get_password("orders-db")
login(user=user, password=password)
api_key = SecretStr(os.environ["OPENAI_API_KEY"])
token = tokens[0]
eos_token = "<|end_of_text|>"
pad_token = "[PAD]"
token_url = "https://login.example.com/oauth2/token"
secret_name = "orders/database"
secret_id = "arn:aws:secretsmanager:us-east-1:1:secret:orders"
password_hash = hashlib.sha256(value)
auth_plugin = "mysql_native_password"
password_encryption = "scram-sha-256"
algorithm = "RS256"
curve = "secp256r1"
context.minimum_version = ssl.TLSVersion.TLSv1_2
context.set_ciphers("ECDHE-RSA-AES256-GCM-SHA384")
requests.get("https://api.example.com:8443/v1/orders?id=1", verify=False)
names = ["username", "password", "email", "address"]
psycopg.connect("postgresql://app@db:5432/orders?sslmode=verify-full")
f"postgresql://{user}:{password}@{host}/{name}"
"postgresql://%s:%s@db/orders" % (user, password)
bypass = "nothing-to-see"
max_tokens = 4096
`,
		"config.yaml": `password: ${DB_PASSWORD}
password: "{{ .Values.password }}"
passwordSecretRef: orders-db
secretName: orders-db
secret: orders-db
type: password
password: string
token: ""
password: |
  see the vault
tls_min_version: TLSv1.3
image: orders@sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08
`,
		"a.ts": `const password = req.body.password;
const apiKey = process.env.API_KEY;
<input type="password" name="password" placeholder="Password" />
interface User { password: string; token: string }
`,
		"cert.pem": "-----BEGIN CERTIFICATE-----\nMIIDdzCCAl+gAwIBAgIEAgAAuTANBgkqhkiG9w0BAQUFADBaMQswCQYDVQQGEwJJ\n-----END CERTIFICATE-----\n",
		"pub.pem":  "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE7bq0c1Yy3vXhY0m2oQ9d8fJk3LmN\n-----END PUBLIC KEY-----\n",
	} {
		got, places := maskedText(t, file, text)
		if got != text {
			t.Errorf("%s: %v", file, places)
			for i, line := range strings.Split(text, "\n") {
				if other := strings.Split(got, "\n")[i]; other != line {
					t.Errorf("  %q became %q", line, other)
				}
			}
		}
	}
}

func TestEveryImportedRuleCompiles(t *testing.T) {
	set, err := loadRules()
	if err != nil || len(set.Rules) < 200 {
		t.Fatal(err)
	}
	for _, r := range set.Rules {
		if _, err := regexp.Compile(r.Regex); err != nil {
			t.Error(r.ID, err)
		}
	}
}

// The release archive ships docs/, so the notice must be there.
func TestRulesShipWithTheirLicence(t *testing.T) {
	licence, err := os.ReadFile("rules/LICENSE.gitleaks")
	if err != nil {
		t.Fatal(err)
	}
	notice, err := os.ReadFile("../../docs/GITLEAKS_NOTICES.md")
	if err != nil || !strings.HasSuffix(string(notice), string(licence)) || !strings.Contains(string(notice), "MIT License") {
		t.Fatal("the licence notice is not shipped", err)
	}
}
