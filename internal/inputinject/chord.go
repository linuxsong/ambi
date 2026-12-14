package inputinject

import (
	"errors"
	"slices"
)

// A chord is a batch of modifiers followed by the main key (represented
// by zero), or the reverse on release. Windows sends the batch atomically
// when possible. All backends report the prefix that actually succeeded.
type sendKeys func(keys []Mods, down bool) (int, error)

func chord(held *Mods, mods Mods, down bool, send sendKeys) error {
	if down {
		mods &^= *held
	} else {
		mods &= *held
	}
	var keys []Mods
	for m := ModShift; m <= ModMeta; m <<= 1 {
		if mods&m != 0 {
			keys = append(keys, m)
		}
	}
	keys = append(keys, 0)
	if !down {
		slices.Reverse(keys)
	}
	n, err := send(keys, down)
	for _, m := range keys[:n] {
		if down {
			*held |= m
		} else {
			*held &^= m
		}
	}
	if err == nil {
		return nil
	}
	// Undo only new presses. For a partial release finish the unsent
	// suffix, even if one of the individual releases also fails.
	if down {
		keys = keys[:n]
		slices.Reverse(keys)
	} else {
		keys = keys[n:]
	}
	return errors.Join(err, releaseKeys(held, keys, send))
}

func releaseKeys(held *Mods, keys []Mods, send sendKeys) error {
	var err error
	for _, m := range keys {
		if _, e := send([]Mods{m}, false); e != nil {
			err = errors.Join(err, e)
		} else {
			*held &^= m
		}
	}
	return err
}

// Retry any modifiers still held after a failed cleanup or interrupted test.
func releaseModifiers(held *Mods, send sendKeys) {
	var keys []Mods
	for m := ModMeta; m != 0; m >>= 1 {
		if *held&m != 0 {
			keys = append(keys, m)
		}
	}
	_ = releaseKeys(held, keys, send)
}
