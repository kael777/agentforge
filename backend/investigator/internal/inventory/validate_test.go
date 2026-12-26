package inventory

import "testing"

func TestInstanceValidate(t *testing.T) {
	tests := []struct {
		name     string
		instance Instance
		wantErr  bool
	}{
		{
			name:     "valid",
			instance: Instance{ID: "api-02", Host: "node-b"},
		},
		{
			// 格式正确就能通过单实例校验。主机是否在清单中由 Inventory 检查。
			name:     "no_host_lookup",
			instance: Instance{ID: "api-02", Host: "unlisted-node"},
		},
		{
			name:     "empty_id",
			instance: Instance{Host: "node-b"},
			wantErr:  true,
		},
		{
			name:     "id_starts_with_digit",
			instance: Instance{ID: "2api", Host: "node-b"},
			wantErr:  true,
		},
		{
			name:     "id_contains_slash",
			instance: Instance{ID: "shop/api-02", Host: "node-b"},
			wantErr:  true,
		},
		{
			name:     "empty_host",
			instance: Instance{ID: "api-02"},
			wantErr:  true,
		},
		{
			name:     "uppercase_host",
			instance: Instance{ID: "api-02", Host: "Node-B"},
			wantErr:  true,
		},
		{
			name:     "host_with_space",
			instance: Instance{ID: "api-02", Host: "node-b "},
			wantErr:  true,
		},
		{
			name:     "host_with_port",
			instance: Instance{ID: "api-02", Host: "node-b:15555"},
			wantErr:  true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.instance.Validate()
			gotErr := err != nil
			if gotErr != tc.wantErr {
				t.Errorf("Instance.Validate() err = %v, wantErr = %t", err, tc.wantErr)
			}
		})
	}
}
