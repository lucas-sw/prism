package main

import "fmt"

// validate 执行四项编译期阻断校验。
func validate(p *Protocol) error {
	if len(p.Roles) == 0 {
		return fmt.Errorf("%s: protocol.roles is empty", p.Source)
	}

	seen := make(map[uint32]string, len(p.Commands))
	msgOwner := make(map[string]uint32, len(p.Commands))
	for _, c := range p.Commands {
		// 0. cmd16 分帧只有 1 字节命令号，超出会被 byte(cmd) 静默截断，
		//    必须在生成期拦住（例如 0x100 会变成 0x00）。
		if c.Code > 0xFF {
			return fmt.Errorf("%s: code 0x%X for %s exceeds framing %q limit (0x00-0xFF)",
				p.Source, c.Code, c.Name, p.Framing)
		}

		// 1. code 重复
		if prev, dup := seen[c.Code]; dup {
			return fmt.Errorf("%s: duplicate code 0x%02X (%s and %s)", p.Source, c.Code, prev, c.Name)
		}
		seen[c.Code] = c.Name

		// 2. 同一消息名不得出现在多条命令中（会生成冲突的常量与方法）
		if owner, dup := msgOwner[c.Name]; dup {
			return fmt.Errorf("%s: message %q is reused by command 0x%02X (already used by 0x%02X)",
				p.Source, c.Name, c.Code, owner)
		}
		msgOwner[c.Name] = c.Code

		// 3. 应答号允许共用：暂不区分，由业务自行保证语义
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
