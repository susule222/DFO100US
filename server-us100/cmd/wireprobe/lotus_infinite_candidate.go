package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"time"

	"dfolan/internal/catalog"
	"dfolan/internal/events"
	"dfolan/internal/game/protocol"
	"dfolan/internal/storage"
)

// lotusInfiniteReplay backs the offline replay and the explicitly pinned
// combined lab. The stock client does not opt into this dispatcher.
type lotusInfiniteReplay struct {
	account, role         int64
	source, season, owner string
	mode                  catalog.LegacyLotusMode
	normal                [40]byte
	finishLab             lotusNativeFinishLab
}

type lotusNativeFinishLab struct{ verified bool }

const lotusFinishImageSHA = "718389ee02441f45babe94f36332910235c8320ff7338af158c8986a9a8f5af9"

// loadLotusNativeFinishLab accepts only the disposable client's verified
// stage-count branch. It is not a production option. The
// unmodified client must not receive the candidate's fiftieth correct ACK.
func loadLotusNativeFinishLab(path string) (lotusNativeFinishLab, error) {
	sha, err := wisdomPreviewFingerprint(path)
	if err != nil || sha != lotusFinishImageSHA {
		return lotusNativeFinishLab{}, fmt.Errorf("unverified Lotus laboratory client")
	}
	return lotusNativeFinishLab{verified: true}, nil
}

func (v lotusInfiniteReplay) withNativeFinishLab(lab lotusNativeFinishLab) (lotusInfiniteReplay, error) {
	if !lab.verified || binary.LittleEndian.Uint32(v.normal[0x20:0x24]) != 0 {
		return lotusInfiniteReplay{}, fmt.Errorf("Lotus laboratory finish needs the verified client and a fresh mode-2 round")
	}
	v.finishLab = lab
	return v, nil
}

type lotusInfiniteReplayReply struct {
	packets []outboundPacket
	next    *storage.LotusInfiniteCursor
	settled events.LotusInfiniteResult // typed candidate result, never serialized as a native popup ACK
}

func (v lotusInfiniteReplay) act(ctx context.Context, store *storage.Store, day string, now time.Time,
	cmd uint16, body []byte, cursor *storage.LotusInfiniteCursor, seed [events.LotusInfiniteQuestions]byte,
) (lotusInfiniteReplayReply, error) {
	var reply lotusInfiniteReplayReply
	r, err := protocol.DecodeLotusUIAction(body)
	if store == nil || err != nil || cmd != protocol.CmdEventQuery || r.Mode != 2 || r.Selection > 1 {
		return reply, fmt.Errorf("invalid candidate Lotus infinite request")
	}
	op := storage.LotusInfiniteMutation{Action: storage.LotusBegin, Day: day, Now: now, Owner: v.owner, Seed: seed}
	if r.Op == protocol.LotusChoice {
		op.Action, op.Side = storage.LotusChoose, r.Selection
	} else if r.Op == protocol.LotusLeave {
		op.Action = storage.LotusLeave
	}
	err = store.PrepareLotusInfiniteReplay(ctx, v.account, v.role, v.source, v.season, v.mode, op, cursor,
		func(st events.LotusInfiniteState, correct, ended bool) error {
			switch r.Op {
			case protocol.LotusStart:
				// Start copies the NOTI cache first. Keep the lobby projection
				// out of the choice animation path.
				home, err := protocol.LotusProgressWithInfiniteHome(v.normal, st.Remaining(v.mode), st.Best.Score)
				if err != nil {
					return err
				}
				p, err := protocol.LotusAck(r, false)
				if err != nil {
					return err
				}
				reply.packets = []outboundPacket{
					{"event_618_infinite_candidate_start_status", 0, protocol.NotiLotusProgress, home[:]},
					{"event_618_infinite_candidate_start_ack", 1, protocol.CmdEventQuery, p},
				}
				reply.next = &storage.LotusInfiniteCursor{AttemptID: st.AttemptID, Answered: st.Score}
				return nil
			case protocol.LotusLeave:
				// Native action 5 is followed by a local transition or a
				// distinct start. Its ACK slot has no client callback.
				if ended {
					last := st.LastResult
					if cursor == nil || last.AttemptID != cursor.AttemptID || last.CharacterID != v.role ||
						last.Outcome != events.LotusInfiniteTimeout || last.Score != cursor.Answered {
						return fmt.Errorf("invalid Lotus infinite close-time timeout")
					}
					reply.settled = last
				}
				return nil
			case protocol.LotusChoice:
				// Encoded below.
			default:
				return fmt.Errorf("unsupported Lotus infinite replay action")
			}
			var result protocol.LotusInfiniteChoiceResponse
			if ended {
				last := st.LastResult
				if cursor == nil || last.AttemptID != cursor.AttemptID || last.CharacterID != v.role {
					return fmt.Errorf("missing committed Lotus infinite result")
				}
				reply.settled = last
				switch last.Outcome {
				case events.LotusInfinitePerfect:
					if !correct || last.Score != events.LotusInfiniteQuestions {
						return fmt.Errorf("invalid perfect Lotus infinite result")
					}
					if !v.finishLab.verified {
						// No original mode-2 perfect ACK.
						return nil
					}
					// In the pinned laboratory copy only, this correct
					// callback advances to the reused native result panel.
					p, err := protocol.LotusAck(r, true)
					if err != nil {
						return err
					}
					reply.packets = []outboundPacket{{"event_618_lab_perfect_correct_ack", 1, protocol.CmdEventQuery, p}}
					return nil
				case events.LotusInfiniteTimeout:
					if correct || last.Score != cursor.Answered {
						return fmt.Errorf("invalid timed-out Lotus infinite result")
					}
					// The original client has its own timer; never
					// invent a wrong answer.
					return nil
				case events.LotusInfiniteWrong:
					if correct || last.Score != cursor.Answered {
						return fmt.Errorf("invalid wrong-choice Lotus infinite result")
					}
					result = protocol.LotusInfiniteWrongChoice
				default:
					return fmt.Errorf("unknown candidate Lotus infinite result")
				}
			} else {
				if !correct || cursor == nil || st.Score != cursor.Answered+1 {
					return fmt.Errorf("invalid candidate Lotus infinite advancement")
				}
				result = protocol.LotusInfiniteContinue
				reply.next = &storage.LotusInfiniteCursor{AttemptID: st.AttemptID, Answered: st.Score}
			}
			p, err := protocol.LotusInfiniteChoiceAck(r, result)
			if err != nil {
				return err
			}
			reply.packets = []outboundPacket{{"event_618_infinite_candidate_choice_ack", 1, protocol.CmdEventQuery, p}}
			return nil
		})
	if err != nil {
		return lotusInfiniteReplayReply{}, err
	}
	return reply, nil
}

// settledHome is for a subsequent explicit home view, not the active
// animation. It recovers a settled score even when no terminal ACK exists.
func (v lotusInfiniteReplay) settledHome(ctx context.Context, store *storage.Store, attempt uint64, day string,
	now time.Time,
) (outboundPacket, events.LotusInfiniteResult, error) {
	if store == nil {
		return outboundPacket{}, events.LotusInfiniteResult{}, fmt.Errorf("missing Lotus candidate storage")
	}
	result, ok, err := store.SettledLotusInfiniteAttempt(ctx, v.account, v.role, v.source, v.season, attempt)
	if err != nil || !ok {
		return outboundPacket{}, events.LotusInfiniteResult{}, fmt.Errorf("no settled Lotus attempt for this role: %v", err)
	}
	home, err := projectLotusInfiniteHome(ctx, store, v.account, v.role, v.source, v.season, day, now, v.mode, v.normal)
	if err != nil {
		return outboundPacket{}, events.LotusInfiniteResult{}, err
	}
	return home, result, nil
}

// projectLotusInfiniteHome renders the combined lab's candidate NOTI2160
// from isolated storage without touching the normal-mode fields.
func projectLotusInfiniteHome(ctx context.Context, store *storage.Store, account, role int64, source, season, day string,
	now time.Time, mode catalog.LegacyLotusMode, normal [40]byte,
) (outboundPacket, error) {
	if store == nil {
		return outboundPacket{}, fmt.Errorf("missing Lotus candidate storage")
	}
	if _, err := protocol.LotusProgressWithInfiniteHome(normal, 0, 0); err != nil {
		return outboundPacket{}, err
	}
	st, _, _, err := store.MutateLotusInfinite(ctx, account, role, source, season, mode, storage.LotusInfiniteMutation{
		Action: storage.LotusRead, Day: day, Now: now,
	})
	if err != nil {
		return outboundPacket{}, err
	}
	out, err := protocol.LotusProgressWithInfiniteHome(normal, st.Remaining(mode), st.Best.Score)
	if err != nil {
		return outboundPacket{}, err
	}
	return outboundPacket{"event_618_infinite_candidate_home", 0, protocol.NotiLotusProgress, out[:]}, nil
}
