package gsm

// weighting is the weighting filter of the RPE encoder (4.2.13). e
// has 5 zeros before and after its 40 samples.
func weighting(e *[50]int16, x *[40]int16) {
	for k := range 40 {
		l := int32(4096)
		for i, h := range tabH {
			l += int32(e[k+i]) * int32(h)
		}
		x[k] = sat(l >> 13)
	}
}

// gridSelect selects the RPE grid with the most energy (4.2.14).
func gridSelect(x *[40]int16, xm *[13]int16) int16 {
	var mc int16
	var em int32
	for m := range 4 {
		var l int32
		for i := range 13 {
			t := int32(x[m+3*i] >> 2)
			l += t * t
		}
		l <<= 1
		if m == 0 || l > em {
			mc, em = int16(m), l
		}
	}
	for i := range xm {
		xm[i] = x[int(mc)+3*i]
	}
	return mc
}

// expMant finds the exponent and the mantissa of a coded maximum
// (4.2.15).
func expMant(xmaxc int16) (exp, mant int16) {
	if xmaxc > 15 {
		exp = xmaxc>>3 - 1
	}
	mant = xmaxc - exp<<3
	if mant == 0 {
		return -4, 7
	}
	for mant <= 7 {
		mant = mant<<1 | 1
		exp--
	}
	return exp, mant - 8
}

// apcmQuantize codes the RPE samples (4.2.15).
func apcmQuantize(xm *[13]int16, xmc *[13]int16) (xmaxc, exp, mant int16) {
	var xmax int16
	for _, v := range xm {
		if t := abs(v); t > xmax {
			xmax = t
		}
	}
	t := xmax >> 9
	itest := false
	for range 6 {
		itest = itest || t <= 0
		t >>= 1
		if !itest {
			exp++
		}
	}
	xmaxc = add(xmax>>(exp+5), exp<<3)
	exp, mant = expMant(xmaxc)
	t1, t2 := 6-exp, tabNRFAC[mant]
	for i, v := range xm {
		t := int16(int32(v) << t1)
		xmc[i] = mult(t, t2)>>12 + 4
	}
	return xmaxc, exp, mant
}

// apcmInverse decodes the RPE samples (4.2.16).
func apcmInverse(xmc *[13]int16, exp, mant int16, xmp *[13]int16) {
	t1 := tabFAC[mant]
	t2 := sub(6, exp)
	t3 := asl(1, sub(t2, 1))
	for i, c := range xmc {
		t := (c<<1 - 7) << 12
		t = add(multR(t1, t), t3)
		xmp[i] = asr(t, t2)
	}
}

// gridPosition puts the RPE samples on their grid (4.2.17).
func gridPosition(mc int16, xmp *[13]int16, ep []int16) {
	clear(ep[:40])
	for i, v := range xmp {
		ep[int(mc)+3*i] = v
	}
}
