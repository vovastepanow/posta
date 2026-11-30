package web

import (
	"context"
	"strconv"
	"strings"
	"time"

	"posta/internal/jx"
)

// ---- Панель модели ----

func modelStatus(c *Ctx) (any, error) {
	if err := ownerOnly(c); err != nil { return nil, err }
	ctx, cancel := context.WithTimeout(c.R.Context(), 4*time.Second)
	defer cancel()
	ol := c.A.LLM.Ollama
	version := ol.Version(ctx)
	loaded := []jx.M{}
	if version != "" {
		for _, m := range ol.Loaded(ctx) {
			size, vram := m.Size, m.SizeVRAM
			pct := 0
			if size > 0 {
				pct = int(100 * vram / size)
			}
			loaded = append(loaded, jx.M{"name": m.Name, "size_mb": size >> 20, "vram_mb": vram >> 20, "gpu_percent": pct, "context": m.Context, "expires_at": m.ExpiresAt})
		}
	}
	s := c.A.LLMSettings()
	var ver any
	if version != "" {
		ver = version
	}
	return jx.M{"ollama": version != "", "version": ver, "loaded": loaded, "roles": jx.M{"prescreen": s.Roles["prescreen"].Primary.Model, "analysis": s.Roles["analysis"].Primary.Model},
		"gpu": nil, "parser_running": c.A.ParserRunning(c.U.ID), "llm": jx.M{"preset": s.Preset, "spent_today": c.A.LLMSpentToday(), "free_used": c.A.LLM.FreeUsed()}}, nil
}

func modelControl(c *Ctx) (any, error) {
	if err := ownerOnly(c); err != nil { return nil, err }
	started := time.Now()
	ctx := c.R.Context()
	ol := c.A.LLM.Ollama
	s := c.A.LLMSettings()
	var loaded []string
	for _, m := range ol.Loaded(ctx) {
		loaded = append(loaded, m.Name)
	}
	var msg string
	switch c.Str("op") {
	case "load":
		rc, known := s.Roles[llmRole(c.Str("role"))]
		if !known || rc.Primary.Provider != "ollama" {
			return nil, fail(400, "Эта роль работает не на Ollama.")
		}
		if err := ol.Load(ctx, rc.Primary.Model); err != nil {
			return nil, fail(502, err.Error())
		}
		msg = "Загружена " + rc.Primary.Model
	case "unload":
		m := c.Str("model")
		if !contains(loaded, m) {
			return nil, fail(400, "Эта модель сейчас не загружена.")
		}
		ol.Unload(ctx, m)
		msg = "Выгружена " + m
	case "unload_all", "restart":
		for _, m := range loaded {
			ol.Unload(ctx, m)
		}
		msg = "Загруженных моделей не было"
		if len(loaded) > 0 {
			msg = "Выгружены: " + strings.Join(loaded, ", ")
		}
		if c.Str("op") == "restart" {
			target := s.Roles["prescreen"].Primary.Model
			if len(loaded) > 0 {
				target = loaded[0]
			}
			if err := ol.Load(ctx, target); err != nil {
				return nil, fail(502, err.Error())
			}
			msg = "Перезапущена " + target
		}
	default:
		return nil, fail(400, "Неизвестное действие.")
	}
	return ok(jx.M{"message": msg + " за " + strconv.FormatFloat(time.Since(started).Seconds(), 'f', 1, 64) + " с."}), nil
}
