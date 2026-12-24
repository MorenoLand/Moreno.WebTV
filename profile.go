package main

import (
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

const (
	profileWindow     = 10 * time.Second
	profileRateWindow = time.Second
	profileCodeBlock  = 0x100
)

const (
	framePicture = iota
	frameUpload
	framePresent
	frameOverlay
	frameCapture
	frameWait
	framePhases
)

var framePhaseNames = [framePhases]string{"picture", "upload", "present", "overlay", "capture", "wait"}

type profileSpan struct {
	at     time.Time
	took   time.Duration
	phases [framePhases]time.Duration
	waited time.Duration
}

type cpuSample struct {
	at           time.Time
	step, direct int
	cycles       uint64
	stepCycles   uint64
	waited       time.Duration
	pc           uint32
}

type profiler struct {
	active        atomic.Bool
	mu            sync.Mutex
	started       time.Time
	frames, ticks []profileSpan
	pictures      []time.Time
	samples       []cpuSample
	tickAt        time.Time
	tickWaited    time.Duration
	gaps          uint32
}

type spanStats struct{ rate, average, low, worst float64 }

type codeShare struct {
	pc    uint32
	share float64
}

type profileReport struct {
	fps, tps                spanStats
	pictures, speed, mips   float64
	direct, waiting         float64
	stepCycles              uint64
	gaps                    uint32
	frames, ticks           []profileSpan
	worstFrames, worstTicks []profileSpan
	code                    []codeShare
}

func (p *profiler) activate(on bool, now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.started, p.tickAt, p.gaps = now, time.Time{}, 0
	p.frames, p.ticks, p.pictures, p.samples = nil, nil, nil, nil
	p.active.Store(on)
}

func (p *profiler) frame(span profileSpan, pictureChanged bool) {
	if !p.active.Load() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if span.at.Add(-span.took).Before(p.started) {
		return
	}
	p.frames = append(trimSpans(p.frames, span.at), span)
	if pictureChanged {
		p.pictures = append(p.pictures, span.at)
	}
	for len(p.pictures) != 0 && span.at.Sub(p.pictures[0]) > profileRateWindow {
		p.pictures = p.pictures[1:]
	}
}

func (p *profiler) tick(now time.Time, waited time.Duration) {
	if !p.active.Load() {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.tickAt.IsZero() {
		p.ticks = append(trimSpans(p.ticks, now), profileSpan{at: now, took: now.Sub(p.tickAt), waited: waited - p.tickWaited})
	}
	p.tickAt, p.tickWaited = now, waited
}

func (p *profiler) sample(sample cpuSample) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := len(p.samples); n != 0 && sample.step-p.samples[n-1].step < paceSteps {
		return
	}
	for len(p.samples) != 0 && sample.at.Sub(p.samples[0].at) > profileWindow {
		p.samples = p.samples[1:]
	}
	p.samples = append(p.samples, sample)
}

func (p *profiler) audioGap() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.gaps++
}

func (p *profiler) report(now time.Time) profileReport {
	p.mu.Lock()
	defer p.mu.Unlock()
	r := profileReport{gaps: p.gaps, frames: slices.Clone(trimSpans(p.frames, now)), ticks: slices.Clone(trimSpans(p.ticks, now))}
	r.fps, r.tps = measureSpans(r.frames, now), measureSpans(r.ticks, now)
	r.worstFrames, r.worstTicks = worstSpans(r.frames, 3), worstSpans(r.ticks, 3)
	for _, at := range p.pictures {
		if now.Sub(at) <= profileRateWindow {
			r.pictures++
		}
	}
	r.pictures /= max(time.Millisecond, min(profileRateWindow, now.Sub(p.started))).Seconds()
	if len(p.samples) < 2 {
		return r
	}
	last := p.samples[len(p.samples)-1]
	first := slices.IndexFunc(p.samples, func(s cpuSample) bool { return last.at.Sub(s.at) <= profileRateWindow })
	from := p.samples[max(0, min(first, len(p.samples)-2))]
	if seconds, steps := last.at.Sub(from.at).Seconds(), float64(last.step-from.step); seconds > 0 && steps > 0 {
		r.speed = float64(last.cycles-from.cycles) / audioClockCycles / seconds
		r.mips, r.direct = steps/seconds/1e6, float64(last.direct-from.direct)/steps
		r.waiting = (last.waited - from.waited).Seconds() / seconds
	}
	r.stepCycles = last.stepCycles
	hits := map[uint32]int{}
	for _, s := range p.samples {
		hits[s.pc&^(profileCodeBlock-1)]++
	}
	for pc, count := range hits {
		r.code = append(r.code, codeShare{pc, float64(count) / float64(len(p.samples))})
	}
	slices.SortFunc(r.code, func(a, b codeShare) int {
		if a.share != b.share {
			return map[bool]int{true: -1, false: 1}[a.share > b.share]
		}
		return int(int64(a.pc) - int64(b.pc))
	})
	r.code = r.code[:min(4, len(r.code))]
	return r
}

func trimSpans(spans []profileSpan, now time.Time) []profileSpan {
	for len(spans) != 0 && now.Sub(spans[0].at) > profileWindow {
		spans = spans[1:]
	}
	return spans
}

func worstSpans(spans []profileSpan, count int) []profileSpan {
	worst := slices.Clone(spans)
	slices.SortFunc(worst, func(a, b profileSpan) int { return int(b.took - a.took) })
	return worst[:min(count, len(worst))]
}

func measureSpans(spans []profileSpan, now time.Time) spanStats {
	if len(spans) == 0 {
		return spanStats{}
	}
	total, recent, count := time.Duration(0), time.Duration(0), 0
	for _, span := range spans {
		total += span.took
		if now.Sub(span.at) <= profileRateWindow {
			recent += span.took
			count++
		}
	}
	stats := spanStats{average: total.Seconds() * 1000 / float64(len(spans))}
	if pending := now.Sub(spans[len(spans)-1].at); count != 0 {
		if pending > recent/time.Duration(count) {
			recent += pending
		}
		stats.rate = float64(count) / recent.Seconds()
	}
	slowest, sum := worstSpans(spans, max(1, len(spans)/100)), time.Duration(0)
	for _, span := range slowest {
		sum += span.took
	}
	stats.low, stats.worst = float64(len(slowest))/sum.Seconds(), slowest[0].took.Seconds()*1000
	return stats
}

type frameTimer struct {
	last time.Time
	span profileSpan
}

func (t *frameTimer) mark(phase int) {
	now := time.Now()
	t.span.phases[phase] += now.Sub(t.last)
	t.span.took += now.Sub(t.last)
	t.last = now
}

func (t *frameTimer) finish() profileSpan {
	span := t.span
	span.at, t.span = t.last, profileSpan{}
	return span
}
