package gsm

// lpcAnalysis finds the coded log area ratios of a frame (4.2.4 to
// 4.2.7). It changes the scale of s, as the standard does.
func lpcAnalysis(s *[160]int16, larc *[8]int16) {
	var acf [9]int32
	autocorrelation(s, &acf)
	var r [8]int16
	reflection(&acf, &r)
	for i := range r {
		// Transformation to log area ratios.
		t := abs(r[i])
		switch {
		case t < 22118:
			t >>= 1
		case t < 31130:
			t -= 11059
		default:
			t = (t - 26112) << 2
		}
		if r[i] < 0 {
			t = -t
		}
		r[i] = t
	}
	quantize(&r, larc)
}

// autocorrelation computes the autocorrelation of s with dynamic
// scaling (4.2.4).
func autocorrelation(s *[160]int16, acf *[9]int32) {
	var smax int16
	for _, v := range s {
		if t := abs(v); t > smax {
			smax = t
		}
	}
	var scal int16
	if smax != 0 {
		scal = 4 - norm(int32(smax)<<16)
	}
	if scal > 0 {
		f := int16(16384 >> (scal - 1))
		for k := range s {
			s[k] = multR(s[k], f)
		}
	}
	for i := range 160 {
		for k := 0; k <= 8 && k <= i; k++ {
			acf[k] += int32(s[i]) * int32(s[i-k])
		}
	}
	for k := range acf {
		acf[k] <<= 1
	}
	if scal > 0 {
		for k := range s {
			s[k] = int16(int32(s[k]) << scal)
		}
	}
}

// reflection computes the reflection coefficients with the Schur
// recursion (4.2.5).
func reflection(lacf *[9]int32, r *[8]int16) {
	if lacf[0] == 0 {
		*r = [8]int16{}
		return
	}
	t := norm(lacf[0])
	var acf, p, k [9]int16
	for i := range acf {
		acf[i] = int16((lacf[i] << t) >> 16)
	}
	copy(k[1:8], acf[1:8])
	p = acf
	for n := 1; n <= 8; n++ {
		t := abs(p[1])
		if p[0] < t {
			for i := n - 1; i < 8; i++ {
				r[i] = 0
			}
			return
		}
		ri := div(t, p[0])
		if p[1] > 0 {
			ri = -ri
		}
		r[n-1] = ri
		if n == 8 {
			return
		}
		p[0] = add(p[0], multR(p[1], ri))
		for m := 1; m <= 8-n; m++ {
			p[m] = add(p[m+1], multR(k[m], ri))
			k[m] = add(k[m], multR(p[m+1], ri))
		}
	}
}

// larStep is the quantizer of one log area ratio.
type larStep struct{ a, b, mac, mic, inva int16 }

// larSteps are the quantizers of the eight log area ratios (table
// 4.1 and 4.2).
var larSteps = [8]larStep{
	{20480, 0, 31, -32, 13107}, {20480, 0, 31, -32, 13107},
	{20480, 2048, 15, -16, 13107}, {20480, -2560, 15, -16, 13107},
	{13964, 94, 7, -8, 19223}, {15360, -1792, 7, -8, 17476},
	{8534, -341, 3, -4, 31454}, {9036, -1144, 3, -4, 29708},
}

// quantize codes the log area ratios (4.2.7).
func quantize(lar, larc *[8]int16) {
	for i, st := range larSteps {
		t := add(add(mult(st.a, lar[i]), st.b), 256) >> 9
		switch {
		case t > st.mac:
			larc[i] = st.mac - st.mic
		case t < st.mic:
			larc[i] = 0
		default:
			larc[i] = t - st.mic
		}
	}
}

// decodeLAR decodes the coded log area ratios (4.2.8).
func decodeLAR(larc *[8]int16, larpp *[8]int16) {
	for i, st := range larSteps {
		t := int16(int32(add(larc[i], st.mic)) << 10)
		t = sub(t, st.b<<1)
		t = multR(st.inva, t)
		larpp[i] = add(t, t)
	}
}

// The interpolations of the log area ratios in a frame (4.2.9.1).
func coef0to12(j1, j *[8]int16, out *[8]int16) {
	for i := range out {
		out[i] = add(add(j1[i]>>2, j[i]>>2), j1[i]>>1)
	}
}

func coef13to26(j1, j *[8]int16, out *[8]int16) {
	for i := range out {
		out[i] = add(j1[i]>>1, j[i]>>1)
	}
}

func coef27to39(j1, j *[8]int16, out *[8]int16) {
	for i := range out {
		out[i] = add(add(j1[i]>>2, j[i]>>2), j[i]>>1)
	}
}

// larToRP computes the reflection coefficients of the log area ratios
// (4.2.9.2).
func larToRP(lar *[8]int16) {
	for i, v := range lar {
		t := abs(v)
		switch {
		case t < 11059:
			t <<= 1
		case t < 20070:
			t += 11059
		default:
			t = add(t>>2, 26112)
		}
		if v < 0 {
			t = -t
		}
		lar[i] = t
	}
}

// interpolate runs f on the four parts of a frame with the
// interpolated coefficients (4.2.9).
//
//   - j1, j: the log area ratios of the last frame and of this frame.
//   - rp: scratch space for the coefficients.
//   - f: the filter; from and n give the samples of the part.
func interpolate(j1, j, rp *[8]int16, f func(rp *[8]int16, from, n int)) {
	coef0to12(j1, j, rp)
	larToRP(rp)
	f(rp, 0, 13)
	coef13to26(j1, j, rp)
	larToRP(rp)
	f(rp, 13, 14)
	coef27to39(j1, j, rp)
	larToRP(rp)
	f(rp, 27, 13)
	*rp = *j
	larToRP(rp)
	f(rp, 40, 120)
}
