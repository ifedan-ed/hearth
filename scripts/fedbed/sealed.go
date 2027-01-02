package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"hearth/internal/talk"
	"hearth/internal/talk/talktest"
)

// device seals and opens in an Encrypted chat of two as a person's device
// does. The wraps it sends hold no key (talktest): in their place, made has
// every key by its commitment, and a device opens with the one its own
// server names to it.
type device struct {
	*person
	room int64
	made map[string][]byte
}

// seen is the chat as its person's server gives it now.
type seen struct {
	gen        int32
	rotate     bool
	number, me int64
	members    []int64
	keys       map[int32][]byte
}

func (d *device) see() (v seen, err error) {
	a, err := d.call(200, "GET", "/talk/rooms", nil)
	if err != nil {
		return v, err
	}
	var l struct {
		Rooms []struct {
			ID      int64
			Gen     int32
			Rotate  bool
			Sealing *talk.Sealing
		}
		Keys []struct {
			Room       int64
			Gen        int32
			Commitment []byte
		}
	}
	if err := json.Unmarshal([]byte(a.raw), &l); err != nil {
		return v, err
	}
	for _, r := range l.Rooms {
		if r.ID == d.room && r.Sealing != nil {
			v.gen, v.rotate, v.me = r.Gen, r.Rotate, r.Sealing.Me
			v.number = talk.SealingNumber(r.Sealing.Host, r.Sealing.Room)
		}
	}
	if v.me == 0 {
		return v, fmt.Errorf("%s has no number in chat %d yet", d.at(), d.room)
	}
	v.keys = map[int32][]byte{}
	for _, k := range l.Keys {
		if k.Room == d.room {
			v.keys[k.Gen] = d.made[base64.StdEncoding.EncodeToString(k.Commitment)]
		}
	}
	if a, err = d.call(200, "GET", "/talk/rooms/"+itoa(d.room), nil); err != nil {
		return v, err
	}
	for _, m := range a.list("members") {
		v.members = append(v.members, int64(m["user"].(float64)))
	}
	return v, nil
}

// write seals and sends, under a new key when one is due or asked for, and
// tries again when the chat's keys have moved on.
func (d *device) write(text string, anew bool) error {
	var a answer
	for range 10 {
		v, err := d.see()
		if err != nil {
			return err
		}
		as := d.talk
		as.User = v.me
		body := map[string]any{}
		gen, key := v.gen, v.keys[v.gen]
		if anew || v.rotate || key == nil {
			gen++
			key = make([]byte, 32)
			_, _ = rand.Read(key)
			var ids []string
			for _, m := range v.members {
				ids = append(ids, itoa(m))
			}
			people, err := d.call(200, "GET", "/talk/people/keys?ids="+strings.Join(ids, ","), nil)
			if err != nil {
				return err
			}
			wraps := []map[string]any{}
			for _, k := range people.list("keys") {
				wraps = append(wraps, map[string]any{"user": k["user"], "wrap": talktest.Wrap(k["fingerprint"].(string))})
			}
			commit := talk.Commitment(key, v.number, gen)
			d.made[base64.StdEncoding.EncodeToString(commit)] = key
			body["generation"] = map[string]any{"gen": gen, "commitment": commit, "signature": as.SignGeneration(v.number, gen, commit), "wraps": wraps}
		}
		words, _ := json.Marshal(text)
		body["body"] = as.Seal(key, talktest.Head{Kind: 1, Room: v.number, Generation: gen}, []byte(`{"v":1,"text":`+string(words)+`}`))
		if a, err = d.do("POST", "/talk/rooms/"+itoa(d.room)+"/messages", body); err != nil || a.status == 200 {
			return err
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("%s: %q is not taken: %d %.200s", d.at(), text, a.status, a.raw)
}

// opens waits until the device can check and open a message.
func (d *device) opens(text string) error {
	last := errors.New("it is not there")
	err := within(time.Minute, d.at()+" opens "+text, func() bool {
		v, err := d.see()
		if err != nil {
			last = err
			return false
		}
		a, err := d.call(200, "GET", "/talk/rooms/"+itoa(d.room)+"/messages", nil)
		if err != nil {
			last = err
			return false
		}
		var page talk.Page
		if last = json.Unmarshal([]byte(a.raw), &page); last != nil {
			return false
		}
		last = errors.New("it is not there, or does not open")
		for _, m := range page.Messages {
			h, ok := talk.ParseMessage(m.Body)
			if !ok || h.Room != v.number || v.keys[h.Generation] == nil {
				continue
			}
			signed := false
			for _, k := range page.Signers {
				signed = signed || k.User == m.Sender && k.Pgen == h.SenderPgen && k.Number == h.Sender &&
					ed25519.Verify(k.Key, append([]byte("hearth talk message v1\x00"), m.Body[:len(m.Body)-64]...), m.Body[len(m.Body)-64:])
			}
			if words, ok := talktest.Open(v.keys[h.Generation], m.Body); ok && signed && talk.ReadBody(words).Text == text {
				return true
			}
		}
		return false
	})
	if err != nil {
		return errors.Join(err, last)
	}
	return nil
}

// sealedRestored: harbor, which numbers the chat, is put back from a backup
// of before the chat's last key.
func sealedRestored(p *play) error {
	made := map[string][]byte{}
	dan, ana := &device{person: p.dan, made: made}, &device{person: p.ana, made: made}
	a, err := p.dan.do("POST", "/talk/far", map[string]any{"address": p.ana.at(), "encrypted": true})
	if err == nil && a.code() == "talk_not_encrypted_there" && p.cedar.bin != p.harbor.bin {
		p.note("the other server is of before Encrypted chats between servers")
		return nil
	}
	if dan.room, ana.room, err = sealedChat(p.dan, p.ana); err != nil {
		return err
	}
	both := func(from, to *device, text string, anew bool) error {
		if err := from.write(text, anew); err != nil {
			return err
		}
		return errors.Join(from.opens(text), to.opens(text))
	}
	if err := both(dan, ana, "Under the first key", false); err != nil {
		return err
	}
	if err := p.harbor.backup(); err != nil {
		return err
	}
	if err := both(dan, ana, "Under a key the backup lacks", true); err != nil {
		return err
	}
	if err := p.harbor.restore(); err != nil {
		return err
	}
	at := time.Now()
	if err := within(2*time.Minute, "harbor asks for the last key", func() bool { v, err := dan.see(); return err == nil && v.gen == 2 && v.rotate }); err != nil {
		return err
	}
	p.note("harbor knows of the lost key %v after it is back", time.Since(at).Round(time.Second))
	if err := both(dan, ana, "Dan after the restore", false); err != nil {
		return err
	}
	if err := both(ana, dan, "Ana after the restore", false); err != nil {
		return err
	}
	return both(ana, dan, "Ana under one more key", true)
}

// sealedChat is an Encrypted chat of two who have a Standard one: it needs
// no asking.
func sealedChat(from, to *person) (here, there int64, err error) {
	a, err := from.call(200, "POST", "/talk/far", map[string]any{"address": to.at(), "encrypted": true})
	if err != nil {
		return 0, 0, err
	}
	err = within(time.Minute, to.at()+" has the Encrypted chat", func() bool {
		l, err := to.do("GET", "/talk/rooms", nil)
		for _, r := range l.list("rooms") {
			if err == nil && r["kind"] == "direct" && r["sealing"] != nil {
				there = int64(r["id"].(float64))
			}
		}
		return there != 0
	})
	return a.id(), there, err
}
