package main

import "fmt"

// validate 执行四项编译期阻断校验。
func validate(p *Protocol) error {
	if len(p.Roles) == 0 {
		return fmt.Errorf("%s: protocol.roles is empty", p.Source)
	}
	if p.ReplyMask == 0 {
		return fmt.Errorf("%s: protocol.reply_mask must be non-zero", p.Source)
	}

	seen := make(map[uint32]string, len(p.Commands))
	for _, c := range p.Commands {
		// 1. code 重复
		if prev, dup := seen[c.Code]; dup {
			return fmt.Errorf("%s: duplicate code 0x%02X (%s and %s)", p.Source, c.Code, prev, c.Name)
		}
		seen[c.Code] = c.Name

		// 2. reply_of 与 reply_mask 冲突
		if c.IsReply && c.ReplyOf != c.Code^p.ReplyMask {
			return fmt.Errorf("%s: %s reply_of=0x%02X conflicts with reply_mask 0x%02X (expected 0x%02X)",
				p.Source, c.Name, c.ReplyOf, p.ReplyMask, c.Code^p.ReplyMask)
		}
	}

	for _, c := range p.Commands {
		// 3. no_reply 命令不得存在应答消息
		if c.NoReply && c.HasReply {
			return fmt.Errorf("%s: %s is no_reply but has a reply message", p.Source, c.Name)
		}
		// 4. 同组应答方向矛盾：应答的发起方必须与被应答命令相反
		if c.IsReply {
			req := p.byCodeOf(c.ReplyOf)
			if req == nil {
				return fmt.Errorf("%s: %s replies to unknown code 0x%02X", p.Source, c.Name, c.ReplyOf)
			}
			if c.Group == req.Group && c.Initiator == req.Initiator {
				return fmt.Errorf("%s: group %q reply direction conflict: %s and %s share initiator %q",
					p.Source, c.Group, req.Name, c.Name, c.Initiator)
			}
			if req.NoReply {
				return fmt.Errorf("%s: %s is no_reply but has reply %s", p.Source, req.Name, c.Name)
			}
		}
	}
	return nil
}
