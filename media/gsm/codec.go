package gsm

import "errors"

// The sizes of a frame.
const (
	FrameSamples = 160 // 20 ms at 8 kHz
	FrameBytes   = 33
	magic        = 0xd // the first 4 bits of a frame
)

// ErrFrame tells that a frame is not a GSM 06.10 frame.
var ErrFrame = errors.New("gsm: bad frame")

// params are the parameters of one frame (table 1.1).
type params struct {
	larc  [8]int16
	nc    [4]int16
	bc    [4]int16
	mc    [4]int16
	xmaxc [4]int16
	xmc   [4][13]int16
}

// widths are the bit widths of the log area ratios.
var widths = [8]uint{6, 6, 5, 5, 4, 4, 3, 3}

// bitWriter writes fields with the most significant bit first.
type bitWriter struct {
	b []byte
	n uint // bits written
}

// put writes the low w bits of v.
func (bw *bitWriter) put(v int16, w uint) {
	for i := int(w) - 1; i >= 0; i-- {
		if bw.n%8 == 0 {
			bw.b = append(bw.b, 0)
		}
		if v>>i&1 != 0 {
			bw.b[len(bw.b)-1] |= 0x80 >> (bw.n % 8)
		}
		bw.n++
	}
}

// pack adds the frame of the parameters to b.
func (p *params) pack(b []byte) []byte {
	bw := bitWriter{b: b}
	bw.put(magic, 4)
	for i, w := range widths {
		bw.put(p.larc[i], w)
	}
	for k := range 4 {
		bw.put(p.nc[k], 7)
		bw.put(p.bc[k], 2)
		bw.put(p.mc[k], 2)
		bw.put(p.xmaxc[k], 6)
		for _, x := range p.xmc[k] {
			bw.put(x, 3)
		}
	}
	return bw.b
}

// unpack reads the parameters of a frame.
func (p *params) unpack(b []byte) error {
	if len(b) != FrameBytes || b[0]>>4 != magic {
		return ErrFrame
	}
	n := uint(4)
	get := func(w uint) int16 {
		var v int16
		for range w {
			v = v<<1 | int16(b[n/8]>>(7-n%8)&1)
			n++
		}
		return v
	}
	for i, w := range widths {
		p.larc[i] = get(w)
	}
	for k := range 4 {
		p.nc[k], p.bc[k], p.mc[k], p.xmaxc[k] = get(7), get(2), get(2), get(6)
		for i := range p.xmc[k] {
			p.xmc[k][i] = get(3)
		}
	}
	return nil
}

// Encoder encodes 8 kHz audio. It keeps state between frames: use one
// for each direction of a call.
type Encoder struct {
	z1    int16
	lz2   int32
	mp    int16
	u     [8]int16
	larpp [2][8]int16
	j     int
	dp0   [280]int16
	rp    [8]int16 // scratch for interpolate; in the struct so it does not escape
}

// NewEncoder returns an encoder.
func NewEncoder() *Encoder { return &Encoder{} }

// Encode appends the frame of 160 samples to dst.
func (e *Encoder) Encode(dst []byte, pcm *[FrameSamples]int16) []byte {
	var s [160]int16
	e.preprocess(pcm, &s)
	var p params
	lpcAnalysis(&s, &p.larc)
	e.shortTermAnalysis(&p.larc, &s)
	var ebuf [50]int16
	for k := range 4 {
		// dp0[base:] is the reconstructed residual of this subframe;
		// the 120 samples before it are the history.
		base := 120 + 40*k
		d := s[k*40 : k*40+40]
		p.nc[k], p.bc[k] = ltpParams(d, &e.dp0, base)
		// Long term analysis filtering: the residual goes to ebuf,
		// the prediction to dpp.
		bp := tabQLB[p.bc[k]]
		var dpp [40]int16
		for i := range 40 {
			dpp[i] = multR(bp, e.dp0[base+i-int(p.nc[k])])
			ebuf[5+i] = sub(d[i], dpp[i])
		}
		var x [40]int16
		weighting(&ebuf, &x)
		var xm, xmp [13]int16
		p.mc[k] = gridSelect(&x, &xm)
		var exp, mant int16
		p.xmaxc[k], exp, mant = apcmQuantize(&xm, &p.xmc[k])
		apcmInverse(&p.xmc[k], exp, mant, &xmp)
		gridPosition(p.mc[k], &xmp, ebuf[5:45])
		for i := range 40 {
			e.dp0[base+i] = add(ebuf[5+i], dpp[i])
		}
	}
	copy(e.dp0[:120], e.dp0[160:])
	return p.pack(dst)
}

// preprocess removes the offset and adds the pre-emphasis (4.2.1 to
// 4.2.3).
func (e *Encoder) preprocess(in, out *[160]int16) {
	z1, lz2, mp := e.z1, e.lz2, e.mp
	for k, v := range in {
		so := (v >> 3) << 2
		s1 := so - z1
		z1 = so
		ls2 := int32(s1) << 15
		msp := int16(lz2 >> 15)
		lsp := int16(lz2 - int32(msp)<<15)
		ls2 += int32(multR(lsp, 32735))
		lz2 = lAdd(int32(msp)*32735, ls2)
		lt := lAdd(lz2, 16384)
		msp = multR(mp, -28180)
		mp = int16(lt >> 15)
		out[k] = add(mp, msp)
	}
	e.z1, e.lz2, e.mp = z1, lz2, mp
}

// shortTermAnalysis filters s with the short term analysis filter
// (4.2.8 to 4.2.10).
func (e *Encoder) shortTermAnalysis(larc *[8]int16, s *[160]int16) {
	j := &e.larpp[e.j]
	e.j ^= 1
	j1 := &e.larpp[e.j]
	decodeLAR(larc, j)
	interpolate(j1, j, &e.rp, func(rp *[8]int16, from, n int) {
		u := &e.u
		for k := from; k < from+n; k++ {
			di, sav := s[k], s[k]
			for i := range 8 {
				ui := u[i]
				u[i] = sav
				sav = add(ui, multR(rp[i], di))
				di = add(di, multR(rp[i], ui))
			}
			s[k] = di
		}
	})
}

// ltpParams finds the lag and the coded gain of the long term
// predictor (4.2.11). dp0[base-120:base] is the history.
func ltpParams(d []int16, dp0 *[280]int16, base int) (nc, bc int16) {
	var dmax int16
	for _, v := range d[:40] {
		if t := abs(v); t > dmax {
			dmax = t
		}
	}
	var t, scal int16
	if dmax != 0 {
		t = norm(int32(dmax) << 16)
	}
	if t <= 6 {
		scal = 6 - t
	}
	var wt [40]int16
	for k := range wt {
		wt[k] = d[k] >> scal
	}
	var lmax int32
	nc = 40
	for lambda := 40; lambda <= 120; lambda++ {
		var l int32
		for k := range 40 {
			l += int32(wt[k]) * int32(dp0[base+k-lambda])
		}
		if l > lmax {
			nc, lmax = int16(lambda), l
		}
	}
	lmax <<= 1
	lmax >>= 6 - scal
	var lpower int32
	for k := range 40 {
		v := int32(dp0[base+k-int(nc)] >> 3)
		lpower += v * v
	}
	lpower <<= 1
	if lmax <= 0 {
		return nc, 0
	}
	if lmax >= lpower {
		return nc, 3
	}
	t = norm(lpower)
	r := int16((lmax << t) >> 16)
	sp := int16((lpower << t) >> 16)
	for bc = 0; bc <= 2; bc++ {
		if r <= mult(sp, tabDLB[bc]) {
			break
		}
	}
	return nc, bc
}

// Decoder decodes frames to 8 kHz audio. It keeps state between
// frames: use one for each direction of a call.
type Decoder struct {
	dp0   [280]int16
	nrp   int16
	larpp [2][8]int16
	j     int
	v     [9]int16
	msr   int16
	rp    [8]int16 // scratch for interpolate; in the struct so it does not escape
}

// NewDecoder returns a decoder.
func NewDecoder() *Decoder { return &Decoder{nrp: 40} }

// Decode decodes one 33-byte frame to 160 samples.
func (dc *Decoder) Decode(pcm *[FrameSamples]int16, frame []byte) error {
	var p params
	if err := p.unpack(frame); err != nil {
		return err
	}
	var wt [160]int16
	const base = 120
	for k := range 4 {
		exp, mant := expMant(p.xmaxc[k])
		var xmp [13]int16
		apcmInverse(&p.xmc[k], exp, mant, &xmp)
		var erp [40]int16
		gridPosition(p.mc[k], &xmp, erp[:])
		// Long term synthesis filtering (4.3.2).
		nr := p.nc[k]
		if nr < 40 || nr > 120 {
			nr = dc.nrp
		}
		dc.nrp = nr
		brp := tabQLB[p.bc[k]]
		for i := range 40 {
			dc.dp0[base+i] = add(erp[i], multR(brp, dc.dp0[base+i-int(nr)]))
		}
		copy(wt[k*40:], dc.dp0[base:base+40])
		copy(dc.dp0[:120], dc.dp0[40:160])
	}
	// Short term synthesis filtering (4.3.3 and 4.3.4).
	j := &dc.larpp[dc.j]
	dc.j ^= 1
	j1 := &dc.larpp[dc.j]
	decodeLAR(&p.larc, j)
	interpolate(j1, j, &dc.rp, func(rp *[8]int16, from, n int) {
		v := &dc.v
		for k := from; k < from+n; k++ {
			sri := wt[k]
			for i := 7; i >= 0; i-- {
				sri = sub(sri, multR(rp[i], v[i]))
				v[i+1] = add(v[i], multR(rp[i], sri))
			}
			pcm[k] = sri
			v[0] = sri
		}
	})
	// Postprocessing: de-emphasis, truncation and upscaling (4.3.5
	// to 4.3.7).
	msr := dc.msr
	for k, s := range pcm {
		msr = add(s, multR(msr, 28180))
		pcm[k] = add(msr, msr) &^ 7
	}
	dc.msr = msr
	return nil
}
