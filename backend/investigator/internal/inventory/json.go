package inventory

import (
	"bytes"
	"encoding/json"
)

func decodeStrict(data []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}

// UnmarshalJSON 拒绝未知字段，避免把旧版的顶层 port 静默丢弃。
func (i *Instance) UnmarshalJSON(data []byte) error {
	// 本地类型保留字段和标签，不继承此方法，避免递归调用。
	type wireInstance Instance
	var decoded wireInstance
	if err := decodeStrict(data, &decoded); err != nil {
		return err
	}
	*i = Instance(decoded)
	return nil
}

// UnmarshalJSON 拒绝未支持的探针和错放的字段，避免静默忽略第二种配置。
func (p *ReadinessProbe) UnmarshalJSON(data []byte) error {
	type wireProbe ReadinessProbe
	var decoded wireProbe
	if err := decodeStrict(data, &decoded); err != nil {
		return err
	}
	*p = ReadinessProbe(decoded)
	return nil
}
