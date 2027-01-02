package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/livekit/protocol/livekit"
	lksdk "github.com/livekit/server-sdk-go/v2"
	"github.com/pion/rtp"
	"github.com/pion/webrtc/v4"
)

// line is a caller's waiting room in LiveKit, the Line a session speaks
// through. The agent joins it beside the caller (the SIP service's
// participant): it sends the prompts on a track of its own (player.go)
// and hears the keypad as LiveKit's SIP digits on the data channel. When
// the caller is let in, Bridge joins the meeting's call as the caller's
// guest and passes Opus packets both ways untouched: the caller's track
// into the call, and each voice of the call into the waiting room as a
// track of its own, which the SIP service mixes for the phone as it mixes
// any room. Nothing is decoded or encoded here.
type line struct {
	cfg    Config
	caller Caller
	clips  Clips
	log    *slog.Logger

	room *lksdk.Room
	play *player
	keys chan byte
	gone chan struct{}
	once sync.Once

	mu sync.Mutex
	// While bridged: the meeting's call, the caller's voice in it, and
	// the call's voices in the waiting room by their track's id there.
	call    *lksdk.Room
	toCall  *lksdk.LocalTrack
	joining bool // a Speak under way
	mirrors map[string]*lksdk.LocalTrackPublication
}

// agentIdentity is the agent in waiting rooms.
const agentIdentity = "hearth-dialin"

// openLine joins a waiting room and finds its caller: the SIP service's
// participant, whose identity (sip_ and a hash of the number) and name
// ("Phone" and the number's last four digits) Hearth is told. A room
// whose caller is gone before the agent joined is a line already gone.
func openLine(cfg Config, room string, clips Clips, log *slog.Logger) (*line, Caller, error) {
	c := Caller{Room: room}
	l := &line{cfg: cfg, clips: clips, log: log, play: &player{}, keys: make(chan byte, 32), gone: make(chan struct{})}
	tok, err := cfg.token(claims{Name: "Hearth", Video: &grant{Room: room, RoomJoin: true, CanPublish: ptr(true), CanSubscribe: ptr(true), CanPublishData: ptr(false)}}, agentIdentity)
	if err != nil {
		return nil, c, err
	}
	// The caller's identity, once known (the callbacks below may run
	// before it is).
	var caller sync.Map
	isCaller := func(id string) bool { _, ok := caller.Load(id); return ok }
	cb := lksdk.NewRoomCallback()
	cb.OnDataPacket = func(d lksdk.DataPacket, p lksdk.DataReceiveParams) {
		if k, ok := d.(*livekit.SipDTMF); ok && isCaller(p.SenderIdentity) && len(k.Digit) == 1 {
			select {
			case l.keys <- k.Digit[0]:
			default: // a caller hammering the keys: the rest is dropped
			}
		}
	}
	cb.OnParticipantDisconnected = func(rp *lksdk.RemoteParticipant) {
		if isCaller(rp.Identity()) {
			l.hungUp()
		}
	}
	cb.OnDisconnected = l.hungUp
	cb.OnTrackPublished = func(pub *lksdk.RemoteTrackPublication, rp *lksdk.RemoteParticipant) {
		if rp.Kind() == lksdk.ParticipantSIP && pub.Kind() == lksdk.TrackKindAudio {
			_ = pub.SetSubscribed(true)
		}
	}
	cb.OnTrackSubscribed = func(t *webrtc.TrackRemote, pub *lksdk.RemoteTrackPublication, rp *lksdk.RemoteParticipant) {
		if rp.Kind() == lksdk.ParticipantSIP && t.Kind() == webrtc.RTPCodecTypeAudio {
			go forward(t, pub.Receiver(), l.callerTarget)
		}
	}
	lk, err := lksdk.ConnectToRoomWithToken(cfg.LiveKitURL, tok, cb, lksdk.WithAutoSubscribe(false))
	if err != nil {
		return nil, c, err
	}
	l.room = lk
	speaker, err := opusTrack()
	if err != nil {
		lk.Disconnect()
		return nil, c, err
	}
	speaker.OnBind(func() { _ = speaker.StartWrite(l.play, nil) })
	if _, err := lk.LocalParticipant.PublishTrack(speaker, &lksdk.TrackPublicationOptions{Name: "prompts", Source: livekit.TrackSource_MICROPHONE}); err != nil {
		lk.Disconnect()
		return nil, c, err
	}
	for _, rp := range lk.GetRemoteParticipants() {
		if rp.Kind() != lksdk.ParticipantSIP || !strings.HasPrefix(rp.Identity(), "sip_") {
			continue
		}
		c.Identity, c.Name = rp.Identity(), rp.Name()
		caller.Store(c.Identity, true)
		for _, p := range rp.TrackPublications() {
			if pub, ok := p.(*lksdk.RemoteTrackPublication); ok && pub.Kind() == lksdk.TrackKindAudio && !pub.IsSubscribed() {
				_ = pub.SetSubscribed(true)
			}
		}
		break
	}
	l.caller = c
	if c.Identity == "" || lk.GetParticipantByIdentity(c.Identity) == nil {
		l.hungUp()
	}
	return l, c, nil
}

// opusTrack is a new track of Opus at 48 kHz, as WebRTC sends speech.
func opusTrack() (*lksdk.LocalTrack, error) {
	return lksdk.NewLocalTrack(webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2})
}

func (l *line) hungUp() {
	l.once.Do(func() {
		close(l.gone)
		l.play.stop()
	})
}

func (l *line) Say(p Prompt) <-chan struct{} { return l.play.say(l.clips[p]) }
func (l *line) Keys() <-chan byte            { return l.keys }
func (l *line) Gone() <-chan struct{}        { return l.gone }

// callerTarget is where the caller's voice goes now: the call while
// bridged, nowhere before.
func (l *line) callerTarget() *lksdk.LocalTrack {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.toCall
}

// Bridge joins the meeting's call with the token Hearth gave, under the
// caller's guest, and carries the audio both ways until that connection
// ends.
func (l *line) Bridge(ctx context.Context, j Join) (<-chan struct{}, error) {
	over := make(chan struct{})
	var overOnce sync.Once
	cb := lksdk.NewRoomCallback()
	cb.OnTrackPublished = func(pub *lksdk.RemoteTrackPublication, rp *lksdk.RemoteParticipant) {
		if pub.Kind() == lksdk.TrackKindAudio {
			_ = pub.SetSubscribed(true)
		}
	}
	cb.OnTrackSubscribed = func(t *webrtc.TrackRemote, pub *lksdk.RemoteTrackPublication, rp *lksdk.RemoteParticipant) {
		if t.Kind() == webrtc.RTPCodecTypeAudio {
			l.mirror(t, pub)
		}
	}
	cb.OnTrackUnsubscribed = func(t *webrtc.TrackRemote, pub *lksdk.RemoteTrackPublication, rp *lksdk.RemoteParticipant) {
		l.unmirror(pub.SID())
	}
	cb.OnDisconnected = func() {
		overOnce.Do(func() {
			l.unbridge()
			close(over)
		})
	}
	// Made first: voices already in the call can arrive before the connect
	// returns, and mirror takes back those that find no map.
	l.mu.Lock()
	l.mirrors = map[string]*lksdk.LocalTrackPublication{}
	l.mu.Unlock()
	call, err := lksdk.ConnectToRoomWithToken(l.cfg.LiveKitURL, j.Token, cb, lksdk.WithAutoSubscribe(false))
	if err != nil {
		l.unbridge()
		return nil, err
	}
	l.mu.Lock()
	l.call = call
	l.mu.Unlock()
	l.Speak()
	// Voices in the call before this one came: subscribed now.
	for _, rp := range call.GetRemoteParticipants() {
		for _, p := range rp.TrackPublications() {
			if pub, ok := p.(*lksdk.RemoteTrackPublication); ok && pub.Kind() == lksdk.TrackKindAudio && !pub.IsSubscribed() {
				_ = pub.SetSubscribed(true)
			}
		}
	}
	return over, nil
}

// Speak puts the caller's voice into the call: as they come in, and again
// once a host muted them, or took the microphone from the call's others
// and gave it back. LiveKit answers nothing while the call's host lets them
// not speak, so it is tried beside the call they already hear.
func (l *line) Speak() {
	l.mu.Lock()
	call := l.call
	if call == nil || l.joining {
		l.mu.Unlock()
		return
	}
	if sent, ok := call.LocalParticipant.GetTrackPublication(livekit.TrackSource_MICROPHONE).(*lksdk.LocalTrackPublication); ok {
		l.mu.Unlock()
		sent.SetMuted(false)
		return
	}
	l.joining = true
	l.mu.Unlock()
	go func() {
		voice, err := opusTrack()
		if err == nil {
			_, err = call.LocalParticipant.PublishTrack(voice, &lksdk.TrackPublicationOptions{Name: "phone", Source: livekit.TrackSource_MICROPHONE})
		}
		if err != nil {
			l.log.Info("dialin: the caller's voice is not in the call", "err", err)
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		l.joining = false
		if err == nil && l.call == call {
			l.toCall = voice
		}
	}()
}

// mirror sends one voice of the call into the waiting room.
func (l *line) mirror(t *webrtc.TrackRemote, pub *lksdk.RemoteTrackPublication) {
	local, err := opusTrack()
	if err != nil {
		return
	}
	mine, err := l.room.LocalParticipant.PublishTrack(local, &lksdk.TrackPublicationOptions{Name: "call", Source: livekit.TrackSource_MICROPHONE})
	if err != nil {
		l.log.Warn("dialin: a voice of the call not passed on", "err", err)
		return
	}
	l.mu.Lock()
	if l.mirrors == nil {
		l.mu.Unlock()
		_ = l.room.LocalParticipant.UnpublishTrack(mine.SID())
		return
	}
	l.mirrors[pub.SID()] = mine
	l.mu.Unlock()
	go forward(t, pub.Receiver(), func() *lksdk.LocalTrack { return local })
}

// unmirror stops passing one voice of the call on.
func (l *line) unmirror(sid string) {
	l.mu.Lock()
	mine := l.mirrors[sid]
	delete(l.mirrors, sid)
	l.mu.Unlock()
	if mine != nil {
		_ = l.room.LocalParticipant.UnpublishTrack(mine.SID())
	}
}

// unbridge forgets the call: the caller's voice goes nowhere, the call's
// voices leave the waiting room.
func (l *line) unbridge() {
	l.mu.Lock()
	mirrors := l.mirrors
	l.call, l.toCall, l.mirrors = nil, nil, nil
	l.mu.Unlock()
	for _, m := range mirrors {
		_ = l.room.LocalParticipant.UnpublishTrack(m.SID())
	}
}

// Hangup ends the phone call: the waiting room is closed, which ends the
// SIP service's call.
func (l *line) Hangup(ctx context.Context) {
	if err := l.cfg.deleteRoom(ctx, l.caller.Room); err != nil {
		l.log.Warn("dialin: waiting room not closed", "room", l.caller.Room, "err", err)
	}
	l.hungUp()
}

// close leaves both rooms.
func (l *line) close() {
	l.mu.Lock()
	call := l.call
	l.mu.Unlock()
	if call != nil {
		call.Disconnect()
	}
	l.room.Disconnect()
	l.hungUp()
}

// audioLevelURI names the RTP header extension that carries a packet's
// loudness, which LiveKit reads to tell who is speaking.
const audioLevelURI = "urn:ietf:params:rtp-hdrext:ssrc-audio-level"

// forward passes a received track's packets to the track to() names
// (none: dropped), until the track ends. The header extensions are the
// receiving side's and are dropped, but the loudness is carried over, so
// the call shows the phone speaking.
func forward(t *webrtc.TrackRemote, recv *webrtc.RTPReceiver, to func() *lksdk.LocalTrack) {
	var level uint8
	if recv != nil {
		for _, e := range recv.GetParameters().HeaderExtensions {
			if e.URI == audioLevelURI {
				level = uint8(e.ID)
			}
		}
	}
	for {
		pkt, _, err := t.ReadRTP()
		if err != nil {
			return
		}
		dst := to()
		if dst == nil {
			continue
		}
		var opts *lksdk.SampleWriteOptions
		if level != 0 {
			if b := pkt.GetExtension(level); len(b) > 0 {
				var ext rtp.AudioLevelExtension
				if ext.Unmarshal(b) == nil {
					v := ext.Level
					opts = &lksdk.SampleWriteOptions{AudioLevel: &v}
				}
			}
		}
		pkt.Header.Extension, pkt.Header.ExtensionProfile, pkt.Header.Extensions = false, 0, nil
		// A packet the track cannot send now (its connection mending) is
		// dropped, as a network would.
		_ = dst.WriteRTP(pkt, opts)
	}
}

func ptr[T any](v T) *T { return &v }
