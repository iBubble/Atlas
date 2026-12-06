package proxy

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"path/filepath"
	"strings"
)

// normalizeStaticReferenceImage 将多帧参考图（如手机 HDR/MPO、APNG、GIF）扁平化为单帧静态图，
// 避免上游 MiniMax-H3-Image 因 Pillow 识别到 n_frames > 1 抛出 "image reference must not be animated"。
// 普通单帧静态图像（JPEG/PNG/静态 WebP）保持字节原样透传，避免无谓的二次编码损耗。
func normalizeStaticReferenceImage(f uploadedFile) (uploadedFile, error) {
	if len(f.Data) == 0 {
		return f, nil
	}
	if isMulti, orientation := inspectJPEG(f.Data); isMulti {
		img, err := jpeg.Decode(bytes.NewReader(f.Data))
		if err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q JPEG 解码失败: %w", f.Name, err)
		}
		img = applyExifOrientation(img, orientation)
		var out bytes.Buffer
		if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 95}); err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q JPEG 重编码失败: %w", f.Name, err)
		}
		return uploadedFile{
			Name:        replaceExt(f.Name, ".jpg"),
			ContentType: "image/jpeg",
			Data:        out.Bytes(),
		}, nil
	}
	if isAPNG(f.Data) {
		img, err := png.Decode(bytes.NewReader(f.Data))
		if err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q APNG 解码失败: %w", f.Name, err)
		}
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q PNG 重编码失败: %w", f.Name, err)
		}
		return uploadedFile{
			Name:        replaceExt(f.Name, ".png"),
			ContentType: "image/png",
			Data:        out.Bytes(),
		}, nil
	}
	if isGIF(f.Data) {
		img, err := gif.Decode(bytes.NewReader(f.Data))
		if err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q GIF 解码失败: %w", f.Name, err)
		}
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return uploadedFile{}, fmt.Errorf("参考图 %q 转换静态 PNG 失败: %w", f.Name, err)
		}
		return uploadedFile{
			Name:        replaceExt(f.Name, ".png"),
			ContentType: "image/png",
			Data:        out.Bytes(),
		}, nil
	}
	if isAnimatedWebP(f.Data) {
		return uploadedFile{}, fmt.Errorf("参考图 %q 为动态 WebP，4K 模型不支持动图参考；请刷新页面重新选择上传（浏览器将自动提取静态首帧）或转换为静态 PNG/JPEG", f.Name)
	}
	return f, nil
}

func replaceExt(name, newExt string) string {
	base := strings.TrimSpace(filepath.Base(name))
	if base == "" || base == "." {
		return "reference" + newExt
	}
	ext := filepath.Ext(base)
	if ext == "" {
		return base + newExt
	}
	return strings.TrimSuffix(base, ext) + newExt
}

// inspectJPEG 检测 JPEG 是否包含 MPF 多图扩展段或 EOI 后追加的第二个 SOI 帧，并解析 EXIF 方向（1..8）。
func inspectJPEG(data []byte) (isMultiFrame bool, orientation int) {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return false, 1
	}
	orientation = 1
	pos := 2
	for pos+1 < len(data) {
		if data[pos] != 0xFF {
			pos++
			continue
		}
		for pos < len(data) && data[pos] == 0xFF {
			pos++
		}
		if pos >= len(data) {
			break
		}
		marker := data[pos]
		pos++
		if marker == 0x00 || marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) || marker == 0xD8 {
			continue
		}
		if marker == 0xD9 { // EOI
			if bytes.Contains(data[pos:], []byte{0xFF, 0xD8, 0xFF}) {
				isMultiFrame = true
			}
			break
		}
		if pos+2 > len(data) {
			break
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			break
		}
		payload := data[pos+2 : pos+segLen]
		if marker == 0xE1 && bytes.HasPrefix(payload, []byte("Exif\x00\x00")) {
			if ori := parseExifOrientation(payload[6:]); ori >= 1 && ori <= 8 {
				orientation = ori
			}
		} else if marker == 0xE2 && bytes.HasPrefix(payload, []byte("MPF\x00")) {
			isMultiFrame = true
		}
		pos += segLen
		if marker == 0xDA { // SOS：扫描熵编码数据直至非转义 EOI
			for pos+1 < len(data) {
				if data[pos] == 0xFF && data[pos+1] == 0xD9 {
					if bytes.Contains(data[pos+2:], []byte{0xFF, 0xD8, 0xFF}) {
						isMultiFrame = true
					}
					return isMultiFrame, orientation
				}
				pos++
			}
			break
		}
	}
	return isMultiFrame, orientation
}

func parseExifOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var bo binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 1
	}
	if bo.Uint16(tiff[2:4]) != 0x002A {
		return 1
	}
	ifdOff := int(bo.Uint32(tiff[4:8]))
	if ifdOff < 8 || ifdOff+2 > len(tiff) {
		return 1
	}
	count := int(bo.Uint16(tiff[ifdOff : ifdOff+2]))
	for i := 0; i < count; i++ {
		entry := ifdOff + 2 + i*12
		if entry+12 > len(tiff) {
			break
		}
		if bo.Uint16(tiff[entry:entry+2]) == 0x0112 {
			val := int(bo.Uint16(tiff[entry+8 : entry+10]))
			if val >= 1 && val <= 8 {
				return val
			}
		}
	}
	return 1
}

// applyExifOrientation 根据 EXIF Orientation 标签（1..8）将图像变换为正向视图。
func applyExifOrientation(src image.Image, orientation int) image.Image {
	if orientation <= 1 || orientation > 8 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return src
	}
	outW, outH := w, h
	if orientation >= 5 {
		outW, outH = h, w
	}
	dst := image.NewNRGBA(image.Rect(0, 0, outW, outH))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = w-1-x, y
			case 3:
				dx, dy = w-1-x, h-1-y
			case 4:
				dx, dy = x, h-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = h-1-y, x
			case 7:
				dx, dy = h-1-y, w-1-x
			case 8:
				dx, dy = y, w-1-x
			}
			dst.Set(dx, dy, src.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return dst
}

func isAPNG(data []byte) bool {
	if len(data) < 8 || string(data[:8]) != "\x89PNG\r\n\x1a\n" {
		return false
	}
	pos := 8
	for pos+12 <= len(data) {
		chunkLen := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		chunkType := string(data[pos+4 : pos+8])
		if chunkType == "acTL" {
			return true
		}
		if chunkType == "IDAT" || chunkType == "IEND" {
			return false
		}
		if chunkLen < 0 || pos+12+chunkLen > len(data) {
			break
		}
		pos += 12 + chunkLen
	}
	return false
}

func isGIF(data []byte) bool {
	return len(data) >= 6 && (bytes.HasPrefix(data, []byte("GIF87a")) || bytes.HasPrefix(data, []byte("GIF89a")))
}

func isAnimatedWebP(data []byte) bool {
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WEBP" {
		return false
	}
	pos := 12
	for pos+8 <= len(data) {
		chunkID := string(data[pos : pos+4])
		chunkSize := int(binary.LittleEndian.Uint32(data[pos+4 : pos+8]))
		payloadStart := pos + 8
		if chunkSize < 0 || payloadStart+chunkSize > len(data) {
			break
		}
		if chunkID == "VP8X" && chunkSize >= 1 && (data[payloadStart]&0x02) != 0 {
			return true
		}
		if chunkID == "ANIM" || chunkID == "ANMF" {
			return true
		}
		padded := chunkSize + (chunkSize & 1)
		pos = payloadStart + padded
	}
	return false
}
