package main

import (
	"fmt"
	"math/rand"
	"strings"
	"unicode/utf8"
)

var (
	aiNamePrefixes = []string{
		"剑影", "残月", "孤城", "浮生", "清风", "夜雨", "星辰", "寒冰", "赤焰", "沧澜",
		"凌云", "追风", "逐日", "破晓", "暮雪", "惊蛰", "青衫", "白衣", "墨染", "浅笑",
		"听雨", "观海", "踏雪", "寻梦", "落花", "流年", "倾城", "断水", "苍穹", "玄霜",
		"鬼泣", "狂战", "漫游", "柔道", "散打", "弹药", "机械", "驱魔", "圣骑", "元素",
		"召唤", "战法", "魔道", "刺客", "死灵", "蓝拳", "修罗", "剑魂", "气功", "街霸",
	}
	aiNameSuffixes = []string{
		"如风", "无痕", "倾心", "未央", "之翼", "行者", "剑客", "枪手", "法师", "小生",
		"先生", "少年", "姑娘", "大佬", "萌新", "老哥", "欧皇", "非酋", "同学", "勇士",
		"战神", "归来", "独行", "不败", "之光", "之影", "零式", "七号", "九叔", "十三",
		"一剑", "半夏", "初晴", "微凉", "长安", "洛阳", "赫顿", "艾尔", "西海岸", "格兰",
	}
	aiStandaloneNames = []string{
		"风起赫顿玛尔", "西海岸旧梦", "天空之城旅人", "洛兰小剑神", "格兰之森夜风",
		"阿修罗瞎眼了", "红眼今天零蛋", "漫游左轮卡壳", "鬼泣阵下乘凉", "元素今天放烟花",
		"白手光剑断了", "大枪激光没歪", "奶爸荣誉满级", "召唤宝宝迷路", "剑宗今天拔刀",
		"剑豪樱花落尽", "暗帝影子掉了", "帕拉丁拍地板", "关羽长枪如龙", "四叔变身超时",
		"乌鸡闪电一脚", "战法炫纹满地", "毒王砖头管够", "柔道抱摔空了", "蓝拳拳风带电",
		"男弹药手雷管饱", "女大枪量子制导", "冰结破冰飞刃", "风法真空风暴", "血法蝙蝠满屏",
		"剑魔蛇腹剑长", "暗刃双枪华尔兹", "特工月影秘步", "团长烤肉大会", "巫女符咒乱飞",
		"诱魔七宗罪满", "征战戟破苍穹", "决战枪魂觉醒", "龙神龙息吐满", "精灵骑士炫舞",
		"搬砖小能手", "深渊闪光侠", "神话今天出了", "增幅十二连败", "凯丽今天闭门",
		"克伦特好朋友", "赛丽亚守护者", "土罐今天开空", "风振大弟子", "诺顿炼金学徒",
		"ShadowBlade", "CrimsonArc", "FrostNova", "SilverGun", "AradWalker",
		"StormFist", "MoonDancer", "DawnBreaker", "IronGuard", "StarGazer",
	}
)

func isValidAIName(name string) bool {
	if name == "" || strings.TrimSpace(name) != name || !utf8.ValidString(name) {
		return false
	}
	n := len([]byte(name))
	if n == 0 || n > 18 {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < 0x20 || name[i] == 0x7f {
			return false
		}
	}
	return true
}

func allAINameCandidates() []string {
	seen := make(map[string]bool, 512)
	out := make([]string, 0, 512)
	add := func(name string) {
		if !isValidAIName(name) || seen[name] {
			return
		}
		seen[name] = true
		out = append(out, name)
	}
	for _, s := range aiStandaloneNames {
		add(s)
	}
	for _, p := range aiNamePrefixes {
		for _, s := range aiNameSuffixes {
			if p == s {
				continue
			}
			add(p + s)
		}
	}
	return out
}

// generateRandomAINames returns count unique, protocol-valid player names
// shuffled with seed. Every returned name satisfies US100 parseName constraints
// and is <= 18 UTF-8 bytes so it fits cleanly inside all Town/Party/Auction UI.
func generateRandomAINames(seed int64, count int) []string {
	if count <= 0 {
		return nil
	}
	rng := rand.New(rand.NewSource(seed))
	pool := allAINameCandidates()
	rng.Shuffle(len(pool), func(i, j int) {
		pool[i], pool[j] = pool[j], pool[i]
	})
	out := make([]string, 0, count)
	used := make(map[string]bool, count)
	for _, name := range pool {
		if len(out) >= count {
			break
		}
		used[name] = true
		out = append(out, name)
	}
	for len(out) < count {
		name := randomAIPlayerName(rng, used)
		out = append(out, name)
	}
	return out
}

// randomAIPlayerName picks an unused random AI player name (<= 18 UTF-8 bytes)
// and marks it in used when used != nil.
func randomAIPlayerName(rng *rand.Rand, used map[string]bool) string {
	if rng == nil {
		rng = rand.New(rand.NewSource(1))
	}
	for attempt := 0; attempt < 64; attempt++ {
		var cand string
		switch rng.Intn(4) {
		case 0:
			cand = aiStandaloneNames[rng.Intn(len(aiStandaloneNames))]
		case 1, 2:
			p := aiNamePrefixes[rng.Intn(len(aiNamePrefixes))]
			s := aiNameSuffixes[rng.Intn(len(aiNameSuffixes))]
			if p != s {
				cand = p + s
			}
		case 3:
			p := aiNamePrefixes[rng.Intn(len(aiNamePrefixes))]
			cand = fmt.Sprintf("%s%02d", p, 10+rng.Intn(90))
		}
		if !isValidAIName(cand) {
			continue
		}
		if used != nil && used[cand] {
			continue
		}
		if used != nil {
			used[cand] = true
		}
		return cand
	}
	for seq := 100; seq < 99999; seq++ {
		cand := fmt.Sprintf("勇士%d", seq)
		if !isValidAIName(cand) {
			continue
		}
		if used != nil && used[cand] {
			continue
		}
		if used != nil {
			used[cand] = true
		}
		return cand
	}
	return "冒险家01"
}
