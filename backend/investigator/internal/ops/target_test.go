package ops

import "testing"

func TestParseTarget(t *testing.T) {
	tests := []struct {
		name    string // 子测试的名字
		raw     string // 传给 ParseTarget 的输入
		want    Target // 期望返回的目标，省略时为 Target{}
		wantErr bool   // 是否期望报错，省略时为 false
	}{
		{
			name: "shop",
			raw:  "demo/shop",
			want: Target{
				Environment: "demo",
				App:         "shop",
			},
		},
		{
			name: "blog",
			raw:  "demo/blog",
			want: Target{
				Environment: "demo",
				App:         "blog",
			},
		},
		{
			name: "single_letter_names",
			raw:  "a/b",
			want: Target{Environment: "a", App: "b"},
		},
		{
			name: "digits_and_hyphens",
			raw:  "lab-2/shop-v3",
			want: Target{Environment: "lab-2", App: "shop-v3"},
		},
		{
			name: "valid_syntax_without_authorization_check",
			raw:  "other/shop",
			want: Target{Environment: "other", App: "shop"},
		},
		{name: "missing_separator", raw: "shop", wantErr: true},
		{name: "empty_app", raw: "demo/", wantErr: true},
		{name: "empty_env", raw: "/shop", wantErr: true},
		{name: "too_many_segments", raw: "demo/shop/api", wantErr: true},
		{name: "env_starts_with_digit", raw: "2demo/shop", wantErr: true},
		{name: "app_starts_with_digit", raw: "demo/2shop", wantErr: true},
		{name: "env_starts_with_hyphen", raw: "-demo/shop", wantErr: true},
		{name: "app_starts_with_hyphen", raw: "demo/-shop", wantErr: true},
		{name: "uppercase_env", raw: "Demo/shop", wantErr: true},
		{name: "uppercase_in_app", raw: "demo/myShop", wantErr: true},
		{name: "leading_space", raw: " demo/shop", wantErr: true},
		{name: "trailing_space", raw: "demo/shop ", wantErr: true},
		{name: "embedded_space", raw: "demo/my shop", wantErr: true},
		{name: "trailing_newline", raw: "demo/shop\n", wantErr: true},
		{name: "underscore", raw: "dev_env/shop", wantErr: true},
		{name: "dot", raw: "demo/shop.v2", wantErr: true},
		{name: "non_ascii", raw: "demo/商城", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseTarget(tc.raw)

			gotErr := err != nil
			if gotErr != tc.wantErr {
				t.Fatalf("ParseTarget(%q) err = %v, wantErr = %t", tc.raw, err, tc.wantErr)
			}

			if got != tc.want {
				t.Errorf("ParseTarget(%q) = %+v, want %+v", tc.raw, got, tc.want)
			}
		})
	}
}
