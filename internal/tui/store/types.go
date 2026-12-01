package store

import (
	"strconv"
	"time"

	"github.com/hman-pro/projectlens/internal/storage"
)

type HealthSnapshot struct {
	StartedAt   time.Time
	CompletedAt *time.Time
	CommitSHA   string
	Stage       string
	Status      string
	CodeMetrics map[string]any // metrics of the latest code run; nil when none exists
	HeadCommit  string
	Staleness   time.Duration
}

func (h HealthSnapshot) Duration() time.Duration {
	if h.CompletedAt == nil {
		return 0
	}
	return h.CompletedAt.Sub(h.StartedAt)
}

// StageStat is one stage's latest run. Items is the stage's primary
// metric and ItemsLabel its name (storage.StageItemsKey: files, tables,
// commits, chunks, packages).
type StageStat struct {
	Name             string
	LastRunStartedAt time.Time
	Status           string
	Items            int
	ItemsLabel       string
	Duration         time.Duration
}

type PipelineSnapshot struct {
	Stages []StageStat
}

type TableStat struct {
	Name    string
	EstRows int64
	Bytes   int64
}

type ChunkStats struct {
	Total    int64
	Embedded int64
	ByType   map[string]int64
}

type StorageSnapshot struct {
	Tables []TableStat
	Chunks ChunkStats
}

type IndexRun struct {
	ID                int64
	StartedAt         time.Time
	CompletedAt       *time.Time
	CommitSHA         string
	Stage             string
	Status            string
	ProviderEmbed     string
	ProviderSummarize string
	Metrics           map[string]any
	ErrorText         string
}

func (r IndexRun) Duration() time.Duration {
	if r.CompletedAt == nil {
		return 0
	}
	return r.CompletedAt.Sub(r.StartedAt)
}

// CodeCount renders a code-stage count (files, symbols, edges) from a run's
// metrics, or "—" for any other stage, which has no such count.
func CodeCount(stage string, metrics map[string]any, key string) string {
	if stage != "code" {
		return "—"
	}
	return strconv.Itoa(storage.MetricInt(metrics, key))
}

// CodeCount renders a code-run count (files, symbols, edges) from the latest
// code run, or "—" when no code run exists.
func (h HealthSnapshot) CodeCount(key string) string {
	if h.CodeMetrics == nil {
		return "—"
	}
	return strconv.Itoa(storage.MetricInt(h.CodeMetrics, key))
}

type RunsSnapshot struct {
	Runs []IndexRun
}

type ConfigSnapshot struct {
	EmbeddingProvider     string
	EmbeddingModel        string
	EmbeddingDims         int
	EmbeddingEndpoint     string
	SummarizationProvider string
	SummarizationModel    string
	DBHost                string
	DBName                string
	MCPURL                string
	MCPStatus             string
	MCPLatency            time.Duration
	MCPError              string
}
