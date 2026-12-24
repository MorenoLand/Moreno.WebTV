package main

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"runtime/metrics"
	"slices"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const (
	overlayWidth       = 452
	overlayHeight      = 318
	overlayRefresh     = 200 * time.Millisecond
	overlayLine        = 14
	overlayGraphWidth  = 212
	overlayGraphHeight = 50
)

var (
	overlayBack  = color.RGBA{0, 0, 0, 208}
	overlayLabel = color.RGBA{150, 160, 170, 255}
	overlayText  = color.RGBA{240, 240, 240, 255}
	overlayGood  = color.RGBA{90, 200, 120, 255}
	overlaySlow  = color.RGBA{240, 200, 70, 255}
	overlayBad   = color.RGBA{240, 90, 80, 255}
	overlayGuide = color.RGBA{255, 255, 255, 110}
)

func spanColor(took time.Duration) color.RGBA {
	return map[bool]color.RGBA{true: overlayGood, false: map[bool]color.RGBA{true: overlaySlow, false: overlayBad}[took <= 34*time.Millisecond]}[took <= 20*time.Millisecond]
}

func milliseconds(d time.Duration) float64 { return d.Seconds() * 1000 }

func overlayString(dst *image.RGBA, x, y int, c color.RGBA, text string) {
	drawer := font.Drawer{Dst: dst, Src: image.NewUniform(c), Face: basicfont.Face7x13, Dot: fixed.P(x, y+11)}
	drawer.DrawString(text)
}

func overlayGraph(dst *image.RGBA, x, y int, spans []profileSpan) {
	spans = spans[max(0, len(spans)-overlayGraphWidth):]
	bottom := y + overlayGraphHeight
	for i, span := range spans {
		height, left := min(overlayGraphHeight, max(1, int(milliseconds(span.took)))), x+overlayGraphWidth-len(spans)+i
		draw.Draw(dst, image.Rect(left, bottom-height, left+1, bottom), image.NewUniform(spanColor(span.took)), image.Point{}, draw.Src)
	}
	draw.Draw(dst, image.Rect(x, bottom-17, x+overlayGraphWidth, bottom-16), image.NewUniform(overlayGuide), image.Point{}, draw.Over)
	draw.Draw(dst, image.Rect(x, bottom, x+overlayGraphWidth, bottom+1), image.NewUniform(overlayLabel), image.Point{}, draw.Src)
}

func frameCause(span profileSpan) string {
	order := make([]int, framePhases)
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return cmp.Compare(span.phases[b], span.phases[a]) })
	return fmt.Sprintf("%s %.1f  %s %.1f", framePhaseNames[order[0]], milliseconds(span.phases[order[0]]), framePhaseNames[order[1]], milliseconds(span.phases[order[1]]))
}

func drawProfile(dst *image.RGBA, r profileReport, now time.Time, queued time.Duration, heap, collections uint64) {
	draw.Draw(dst, dst.Bounds(), image.NewUniform(overlayBack), image.Point{}, draw.Src)
	y := 6
	line := func(label, text string) {
		overlayString(dst, 10, y, overlayLabel, label)
		overlayString(dst, 66, y, overlayText, text)
		y += overlayLine
	}
	rate := func(s spanStats) string {
		return fmt.Sprintf("%5.1f  avg %5.1f ms  1%% low %5.1f  worst %6.1f ms", s.rate, s.average, s.low, s.worst)
	}
	line("FPS", rate(r.fps))
	line("TPS", rate(r.tps))
	line("PICTURE", fmt.Sprintf("%5.1f new pictures/s from the guest", r.pictures))
	line("SPEED", fmt.Sprintf("%4.0f%%  %.1f MIPS  %d cycles/instr  %.0f%% direct", r.speed*100, r.mips, r.stepCycles, r.direct*100))
	line("CPU", fmt.Sprintf("%4.0f%% emulating  %.0f%% waiting on audio", (1-r.waiting)*100, r.waiting*100))
	line("AUDIO", fmt.Sprintf("%4d ms queued  %d gaps", queued.Milliseconds(), r.gaps))
	line("HOST", fmt.Sprintf("%4d MB heap  %d GC runs", heap>>20, collections))
	y += 6
	right := overlayWidth - 10 - overlayGraphWidth
	overlayString(dst, 10, y, overlayLabel, "FRAME ms (line 16.7)")
	overlayString(dst, right, y, overlayLabel, "TICK ms (line 16.7)")
	y += overlayLine + 2
	overlayGraph(dst, 10, y, r.frames)
	overlayGraph(dst, right, y, r.ticks)
	y += overlayGraphHeight + 8
	worst := func(label string, spans []profileSpan, cause func(profileSpan) string) {
		overlayString(dst, 10, y, overlayLabel, label)
		y += overlayLine
		for i := 0; i < 3; i++ {
			if i < len(spans) {
				overlayString(dst, 10, y, spanColor(spans[i].took), fmt.Sprintf("%7.1f ms", milliseconds(spans[i].took)))
				overlayString(dst, 94, y, overlayText, cause(spans[i]))
				overlayString(dst, 374, y, overlayLabel, fmt.Sprintf("%4.1fs ago", now.Sub(spans[i].at).Seconds()))
			}
			y += overlayLine
		}
	}
	worst("WORST FRAMES", r.worstFrames, frameCause)
	worst("WORST TICKS", r.worstTicks, func(span profileSpan) string {
		return fmt.Sprintf("emulating %.1f  audio wait %.1f", milliseconds(span.took-span.waited), milliseconds(span.waited))
	})
	code := ""
	for _, c := range r.code {
		code += fmt.Sprintf("%08X %.0f%%  ", c.pc, c.share*100)
	}
	line("HOT PC", code)
}

type profileOverlay struct {
	image       *image.RGBA
	refreshAt   time.Time
	collections uint64
}

func (o *profileOverlay) refresh(p *profiler, now time.Time, queued time.Duration) bool {
	if now.Before(o.refreshAt) {
		return false
	}
	samples := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/cycles/total:gc-cycles"}}
	metrics.Read(samples)
	heap, collections := samples[0].Value.Uint64(), samples[1].Value.Uint64()
	if o.image == nil {
		o.image, o.collections = image.NewRGBA(image.Rect(0, 0, overlayWidth, overlayHeight)), collections
	}
	o.refreshAt = now.Add(overlayRefresh)
	drawProfile(o.image, p.report(now), now, queued, heap, collections-o.collections)
	return true
}

func overlayPlacement(outputWidth, outputHeight int32) [4]int32 {
	scale := max(1, min(outputHeight/600, outputWidth/(overlayWidth+16)))
	return [4]int32{8 * scale, 8 * scale, overlayWidth * scale, overlayHeight * scale}
}
