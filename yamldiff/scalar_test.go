package yamldiff

import "testing"

func TestResolveScalarTypes(t *testing.T) {
	cases := []struct {
		raw    string
		quoted bool
		typ    Type
	}{
		{"true", false, TypeBool},
		{"True", false, TypeBool},
		{"TRUE", false, TypeBool},
		{"false", false, TypeBool},
		{"False", false, TypeBool},
		{"FALSE", false, TypeBool},
		{"yes", false, TypeString},
		{"no", false, TypeString},
		{"on", false, TypeString},
		{"off", false, TypeString},
		{"~", false, TypeNull},
		{"null", false, TypeNull},
		{"Null", false, TypeNull},
		{"NULL", false, TypeNull},
		{"", false, TypeNull},
		{"080", false, TypeInt},
		{"80", false, TypeInt},
		{"010", false, TypeInt}, // leading zero stays decimal
		{"0o17", false, TypeInt},
		{"0O17", false, TypeInt},
		{"0x1F", false, TypeInt},
		{"0X1f", false, TypeInt},
		{"-0x1F", false, TypeInt},
		{"+42", false, TypeInt},
		{"1", false, TypeInt},
		{"1.0", false, TypeFloat},
		{"1.5", false, TypeFloat},
		{"1e3", false, TypeFloat},
		{"1.5e-2", false, TypeFloat},
		{".inf", false, TypeFloat},
		{".nan", false, TypeFloat},
		{"web", false, TypeString},
		{"nginx:1.25", false, TypeString},
		{"'1'", true, TypeString},
		{`"1"`, true, TypeString},
		{`"true"`, true, TypeString},
		{`"080"`, true, TypeString},
	}
	for _, tc := range cases {
		var v *Value
		if tc.quoted {
			n, err := parseScalarNode(tc.raw, 1, 1)
			if err != nil {
				t.Errorf("parseScalarNode(%q) error: %v", tc.raw, err)
				continue
			}
			v = n.V
		} else {
			v = resolvePlain(tc.raw)
		}
		if v.Type != tc.typ {
			t.Errorf("resolve(%q) type = %s, want %s", tc.raw, v.Type, tc.typ)
		}
	}
}

func TestScalarSemanticEquality(t *testing.T) {
	eq := func(a, b string, want bool) {
		t.Helper()
		va := resolvePlain(a)
		vb := resolvePlain(b)
		if got := ValuesEqual(va, vb); got != want {
			t.Errorf("ValuesEqual(%q,%q)=%v want %v (types %s/%s)", a, b, got, want, va.Type, vb.Type)
		}
	}
	eq("080", "80", true)    // leading zero decimal
	eq("0x1F", "31", true)   // hex
	eq("0o17", "15", true)   // octal
	eq("010", "10", true)    // leading zero decimal, NOT octal 8
	eq("~", "null", true)    // null aliases
	eq("null", "", true)     // empty value
	eq("TRUE", "true", true) // bool spellings
	eq("True", "false", false)
	eq("yes", "true", false) // yes is a string
	eq("no", "false", false)
	eq("1", "1.0", false)   // int vs float
	eq("1", "1e0", false)   // int vs float
	eq("1.0", "1.00", true) // same float
	eq("8080", "8080", true)
}

func TestQuotedVsBare(t *testing.T) {
	q, err := parseScalarNode(`"1"`, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	bare := resolvePlain("1")
	if ValuesEqual(q.V, bare) {
		t.Fatal(`quoted "1" must not equal bare 1`)
	}
	if q.V.Type != TypeString || bare.Type != TypeInt {
		t.Fatalf("types: quoted=%s bare=%s", q.V.Type, bare.Type)
	}
	// Quoted strings with identical content equal each other regardless of
	// quote style.
	sq, err := parseScalarNode(`'hello'`, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	dq, err := parseScalarNode(`"hello"`, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !ValuesEqual(sq.V, dq.V) {
		t.Fatal("single- and double-quoted same content must be equal")
	}
	// Single-quote doubling.
	doubled, err := parseScalarNode(`'it''s'`, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if doubled.V.Str != "it's" {
		t.Fatalf("doubled single quote unescaped to %q", doubled.V.Str)
	}
	// Double-quote escapes.
	esc, err := parseScalarNode(`"a\nb\tc"`, 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if esc.V.Str != "a\nb\tc" {
		t.Fatalf("double escapes = %q", esc.V.Str)
	}
}

func TestKeyIdentityTypeDistinction(t *testing.T) {
	intKey := resolvePlain("8080")
	strKey := &Value{Type: TypeString, Str: "8080", Raw: `"8080"`}
	if intKey.KeyIdentity() == strKey.KeyIdentity() {
		t.Fatal("integer 8080 and string \"8080\" must have distinct key identities")
	}
}

func TestSensitiveKeyNormalization(t *testing.T) {
	sensitive := []string{
		"password", "Password", "PASSWORD",
		"secret", "Secret",
		"token", "Token",
		"apiKey", "API_KEY", "api-key", "API-KEY",
		"privateKey", "PRIVATE_KEY", "private-key",
	}
	for _, k := range sensitive {
		if !IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = false, want true", k)
		}
	}
	not := []string{"passwords", "my-password-x", "username", "name", "containerPort", "apikey2"}
	for _, k := range not {
		if IsSensitiveKey(k) {
			t.Errorf("IsSensitiveKey(%q) = true, want false", k)
		}
	}
}
