package protocol

import "strings"

// Manager gateway.py: the same content block can arrive via Chat, Responses
// or a tool result. Keep only the image reference and its rendering detail.
func imageBlock(part fields) fields {
	var url, detail string
	detail, _ = part["detail"].(string)
	readURL := func(value any) string {
		if ref, ok := value.(fields); ok {
			if d, ok := ref["detail"].(string); ok && d != "" {
				detail = d
			}
			value = ref["url"]
		}
		s, _ := value.(string)
		return s
	}
	switch part["type"] {
	case "input_image", "image_url":
		url = readURL(part["image_url"])
		if url == "" {
			url = readURL(part["url"])
		}
	case "image":
		src, _ := part["source"].(fields)
		switch src["type"] {
		case "url":
			url = readURL(src["url"])
		case "base64":
			data, _ := src["data"].(string)
			media, _ := src["media_type"].(string)
			if media == "" {
				media = "image/png"
			}
			if data != "" && strings.HasPrefix(media, "image/") && !strings.ContainsAny(media, ";,\r\n") {
				url = "data:" + media + ";base64," + data
			}
		}
	}
	if url == "" {
		return nil
	}
	ref := fields{"url": url}
	if detail != "" {
		ref["detail"] = detail
	}
	return fields{"type": "image_url", "image_url": ref}
}
