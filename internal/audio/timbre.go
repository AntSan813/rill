package audio

import (
	"encoding/binary"
	"math"
	"math/bits"
	"slices"

	"github.com/AntSan813/rill/internal/providers"
)

// frameMeasures holds each frame's loudness and timbre: log mel band energies
// relative to the frame's own average, so only the colour of the voice remains.
type frameMeasures struct {
	rms      []float64
	timbre   [][]float64
	duration float64
}

const melBands = 24

func measureFrames(part providers.Audio) frameMeasures {
	if part.SampleRate <= 0 || part.Channels <= 0 {
		return frameMeasures{}
	}
	size := part.SampleRate * VoiceFrameMilliseconds / 1000
	samples := len(part.PCM) / 2 / part.Channels
	if size <= 0 || samples == 0 {
		return frameMeasures{}
	}
	count := (samples + size - 1) / size
	measures := frameMeasures{rms: make([]float64, count), timbre: make([][]float64, count), duration: float64(samples) / float64(part.SampleRate)}
	n := 1 << bits.Len(uint(size-1))
	filters := melFilters(n, part.SampleRate)
	cos, sin := make([]float64, n/2), make([]float64, n/2)
	for k := range cos {
		cos[k], sin[k] = math.Cos(-2*math.Pi*float64(k)/float64(n)), math.Sin(-2*math.Pi*float64(k)/float64(n))
	}
	re, im := make([]float64, n), make([]float64, n)
	for frame := range count {
		start, end := frame*size, min((frame+1)*size, samples)
		clear(re)
		clear(im)
		sum := 0.0
		for i := start; i < end; i++ {
			v := 0.0
			for channel := range part.Channels {
				v += float64(int16(binary.LittleEndian.Uint16(part.PCM[(i*part.Channels+channel)*2:])))
			}
			v /= 32768 * float64(part.Channels)
			sum += v * v
			re[i-start] = v * (0.5 - 0.5*math.Cos(2*math.Pi*float64(i-start)/float64(size)))
		}
		measures.rms[frame] = math.Sqrt(sum / float64(end-start))
		fft(re, im, cos, sin)
		measures.timbre[frame] = bandEnergies(re, im, filters)
	}
	return measures
}

// fft transforms re and im in place. Their length is a power of two; cos and
// sin hold its half-length table of twiddle factors.
func fft(re, im, cos, sin []float64) {
	n := len(re)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			re[i], re[j] = re[j], re[i]
			im[i], im[j] = im[j], im[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half, stride := size/2, n/size
		for start := 0; start < n; start += size {
			for k := range half {
				wr, wi := cos[k*stride], sin[k*stride]
				a, b := start+k, start+k+half
				tr, ti := re[b]*wr-im[b]*wi, re[b]*wi+im[b]*wr
				re[b], im[b] = re[a]-tr, im[a]-ti
				re[a], im[a] = re[a]+tr, im[a]+ti
			}
		}
	}
}

// melFilters spreads triangular bands evenly over the mel scale between 80 Hz
// and 8 kHz, the range where voices differ most.
func melFilters(n, rate int) [][]float64 {
	mel := func(hz float64) float64 { return 2595 * math.Log10(1+hz/700) }
	low, high := mel(80), mel(math.Min(8000, float64(rate)/2))
	edges := make([]float64, melBands+2)
	for i := range edges {
		hz := 700 * (math.Pow(10, (low+(high-low)*float64(i)/float64(melBands+1))/2595) - 1)
		edges[i] = hz * float64(n) / float64(rate)
	}
	filters := make([][]float64, melBands)
	for band := range filters {
		filters[band] = make([]float64, n/2+1)
		left, peak, right := edges[band], edges[band+1], edges[band+2]
		for bin := range filters[band] {
			if x := float64(bin); x > left && x <= peak {
				filters[band][bin] = (x - left) / (peak - left)
			} else if x > peak && x < right {
				filters[band][bin] = (right - x) / (right - peak)
			}
		}
	}
	return filters
}

func bandEnergies(re, im []float64, filters [][]float64) []float64 {
	energies, mean := make([]float64, len(filters)), 0.0
	for band, filter := range filters {
		sum := 0.0
		for bin, weight := range filter {
			if weight > 0 {
				sum += weight * (re[bin]*re[bin] + im[bin]*im[bin])
			}
		}
		energies[band] = math.Log(sum + 1e-12)
		mean += energies[band] / float64(len(filters))
	}
	for band := range energies {
		energies[band] -= mean
	}
	return energies
}

// discriminant fits a two-class linear discriminant to timbre vectors. It is
// reliable only when each class has a second of speech and it sorts at least
// 75% of the training frames correctly, counting both voices equally.
func discriminant(samples [2][][]float64) (func([]float64) int, bool) {
	if len(samples[0]) < 20 || len(samples[1]) < 20 {
		return nil, false
	}
	dims := len(samples[0][0])
	means := [2][]float64{make([]float64, dims), make([]float64, dims)}
	for class, vectors := range samples {
		for _, vector := range vectors {
			for d, v := range vector {
				means[class][d] += v / float64(len(vectors))
			}
		}
	}
	// Pooled spread within each voice, with a small ridge so identical voices
	// and pure test tones stay solvable.
	scatter := make([][]float64, dims)
	for d := range scatter {
		scatter[d] = make([]float64, dims)
		scatter[d][d] = 1e-3
	}
	for class, vectors := range samples {
		for _, vector := range vectors {
			for a := range dims {
				for b := range dims {
					scatter[a][b] += (vector[a] - means[class][a]) * (vector[b] - means[class][b]) / float64(len(vectors))
				}
			}
		}
	}
	difference := make([]float64, dims)
	for d := range difference {
		difference[d] = means[0][d] - means[1][d]
	}
	weights, ok := solve(scatter, difference)
	if !ok {
		return nil, false
	}
	project := func(vector []float64) float64 {
		sum := 0.0
		for d, v := range vector {
			sum += weights[d] * v
		}
		return sum
	}
	threshold := (project(means[0]) + project(means[1])) / 2
	classify := func(vector []float64) int {
		if project(vector) > threshold {
			return 0
		}
		return 1
	}
	accuracy := 0.0
	for class, vectors := range samples {
		correct := 0
		for _, vector := range vectors {
			if classify(vector) == class {
				correct++
			}
		}
		accuracy += float64(correct) / float64(len(vectors)) / 2
	}
	return classify, accuracy >= 0.75
}

// solve returns x with matrix·x = vector by Gauss–Jordan elimination, or false
// when the matrix is singular.
func solve(matrix [][]float64, vector []float64) ([]float64, bool) {
	n := len(vector)
	rows := make([][]float64, n)
	for i := range rows {
		rows[i] = append(slices.Clone(matrix[i]), vector[i])
	}
	for col := range n {
		pivot := col
		for row := col + 1; row < n; row++ {
			if math.Abs(rows[row][col]) > math.Abs(rows[pivot][col]) {
				pivot = row
			}
		}
		if math.Abs(rows[pivot][col]) < 1e-12 {
			return nil, false
		}
		rows[col], rows[pivot] = rows[pivot], rows[col]
		for row := range n {
			if row == col {
				continue
			}
			factor := rows[row][col] / rows[col][col]
			for k := col; k <= n; k++ {
				rows[row][k] -= factor * rows[col][k]
			}
		}
	}
	x := make([]float64, n)
	for i := range x {
		x[i] = rows[i][n] / rows[i][i]
	}
	return x, true
}
