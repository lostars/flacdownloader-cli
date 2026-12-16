package config

import (
	"bytes"
	"errors"
	"io"
	"os"

	"go.yaml.in/yaml/v3"

	"flacdownloader/internal/i18n"
)

func readLimitedYAML(reader io.Reader) (*yaml.Node, error) {
	data, err := io.ReadAll(io.LimitReader(reader, configLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > configLimit {
		return nil, i18n.Error("config file exceeds 1 MiB size limit", "配置文件大小超过 1 MiB 上限")
	}
	return yamlDocument(bytes.NewReader(data))
}

func yamlDocument(reader io.Reader) (*yaml.Node, error) {
	decoder := yaml.NewDecoder(reader)
	var doc yaml.Node
	if err := decoder.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return emptyYAML(), nil
		}
		return nil, err
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, i18n.Error("config must be a YAML mapping", "配置必须是一个 YAML 映射")
	}
	if err := decoder.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, i18n.Error("config must be a single YAML document", "配置必须是单个 YAML 文档")
	}
	return &doc, nil
}

func emptyYAML() *yaml.Node {
	return &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
}

func saveYAML(path string, cfg Config) error {
	doc := emptyYAML()
	file, err := os.Open(path)
	if err == nil {
		doc, err = readLimitedYAML(file)
		_ = file.Close()
		if err == nil {
			err = doc.Decode(new(Config))
		}
		if err != nil {
			return i18n.Errorf("read config %s: %w", "读取配置 %s: %w", path, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	var fields yaml.Node
	if err := fields.Encode(cfg); err != nil {
		return err
	}
	root := doc.Content[0]
	existing := make(map[string]*yaml.Node, len(root.Content)/2)
	for i := 0; i < len(root.Content); i += 2 {
		if key := root.Content[i]; key.Kind == yaml.ScalarNode && key.ShortTag() == "!!str" {
			existing[key.Value] = root.Content[i+1]
		}
	}
	for i := 0; i < len(fields.Content); i += 2 {
		key, value := fields.Content[i], fields.Content[i+1]
		if old := existing[key.Value]; old != nil {
			if old.Kind == value.Kind && old.Tag == value.Tag && old.Value == value.Value {
				continue
			}
			value.HeadComment, value.LineComment, value.FootComment = old.HeadComment, old.LineComment, old.FootComment
			value.Anchor = old.Anchor
			*old = *value
		} else {
			root.Content = append(root.Content, key, value)
		}
	}
	return writePrivate(path, func(writer io.Writer) error {
		encoder := yaml.NewEncoder(writer)
		encoder.SetIndent(2)
		return errors.Join(encoder.Encode(doc), encoder.Close())
	})
}
