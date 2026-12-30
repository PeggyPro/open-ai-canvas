package app

import (
	"encoding/binary"
	"errors"
)

const dialogueRate = 48000

type dialoguePCM struct {
	rate    int
	samples []int16
}

func (p dialoguePCM) durationMs() int64 {
	return (int64(len(p.samples))*1000 + int64(p.rate) - 1) / int64(p.rate)
}

// VoiceStudio 输出为 PCM16，按 RIFF 块解析，兼容含额外元数据的 WAV。
func decodeDialogueWAV(data []byte) (dialoguePCM, error) {
	var p dialoguePCM
	invalid := errors.New("需要完整的单声道或双声道 PCM 16 位 WAV，采样率 8–96 kHz，时长不超过 120 秒")
	le := binary.LittleEndian
	if len(data) < 12 || string(data[:4]) != "RIFF" || string(data[8:12]) != "WAVE" || uint64(le.Uint32(data[4:]))+8 != uint64(len(data)) {
		return p, invalid
	}
	var raw []byte
	channels := 0
	for buf := data[12:]; len(buf) > 0; {
		if len(buf) < 8 {
			return p, invalid
		}
		n := int64(le.Uint32(buf[4:]))
		if n+n%2 > int64(len(buf)-8) {
			return p, invalid
		}
		chunk := buf[8 : 8+n]
		switch string(buf[:4]) {
		case "fmt ":
			if channels != 0 || n < 16 || le.Uint16(chunk) != 1 || le.Uint16(chunk[14:]) != 16 {
				return p, invalid
			}
			channels = int(le.Uint16(chunk[2:]))
			p.rate = int(le.Uint32(chunk[4:]))
			if channels < 1 || channels > 2 || p.rate < 8000 || p.rate > 96000 || int(le.Uint16(chunk[12:])) != channels*2 {
				return p, invalid
			}
		case "data":
			if raw != nil {
				return p, invalid
			}
			raw = chunk
		}
		buf = buf[8+n+n%2:]
	}
	if channels == 0 || len(raw) == 0 || len(raw)%(2*channels) != 0 || len(raw) > 120*p.rate*2*channels {
		return p, invalid
	}
	p.samples = make([]int16, len(raw)/(2*channels))
	for i := range p.samples {
		pos := i * channels * 2
		v := int(int16(le.Uint16(raw[pos:])))
		if channels == 2 {
			v = (v + int(int16(le.Uint16(raw[pos+2:])))) / 2
		}
		p.samples[i] = int16(v)
	}
	return p, nil
}

func encodeDialogueWAV(samples []int16) []byte {
	data := make([]byte, 44+len(samples)*2)
	copy(data, "RIFF")
	le := binary.LittleEndian
	le.PutUint32(data[4:], uint32(len(data)-8))
	copy(data[8:], "WAVEfmt ")
	le.PutUint32(data[16:], 16)
	le.PutUint16(data[20:], 1)
	le.PutUint16(data[22:], 1)
	le.PutUint32(data[24:], dialogueRate)
	le.PutUint32(data[28:], dialogueRate*2)
	le.PutUint16(data[32:], 2)
	le.PutUint16(data[34:], 16)
	copy(data[36:], "data")
	le.PutUint32(data[40:], uint32(len(data)-44))
	for i, v := range samples {
		le.PutUint16(data[44+2*i:], uint16(v))
	}
	return data
}

// 以分镜的起点为时间基准，将各角色的干声放在同一轨，绝不截掉句尾。
func placeDialogue(track []int16, startMs, windowMs int64, p dialoguePCM) error {
	if startMs < 0 || windowMs <= 0 || startMs > 4458 || windowMs > 4458 || len(p.samples) == 0 || p.rate <= 0 {
		return errors.New("无效的对白音频或镜头时间")
	}
	start := int(startMs) * dialogueRate / 1000
	count := (len(p.samples)*dialogueRate + p.rate - 1) / p.rate
	if count > int(windowMs)*dialogueRate/1000 || start+count > len(track) {
		return errors.New("对白超出镜头，请缩短台词或调整分镜时长")
	}
	if p.rate == dialogueRate {
		copy(track[start:], p.samples)
		return nil
	}
	for i := 0; i < count; i++ {
		index, frac := i*p.rate/dialogueRate, i*p.rate%dialogueRate
		a, b := int64(p.samples[index]), int64(p.samples[min(index+1, len(p.samples)-1)])
		track[start+i] = int16(a + (b-a)*int64(frac)/dialogueRate)
	}
	return nil
}
