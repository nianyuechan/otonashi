package textplay

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// maxInputBytes is the hard input ceiling for every textplay command.
const maxInputBytes = 4096

// pinyinGroups is an original, compact high-frequency Hanzi pinyin table.
// Every line is "toneless-syllable:characters"; ü is written as v. Only
// common daily characters and words are included; unknown characters are
// preserved unchanged by every converter.
const pinyinGroups = `
a:阿啊
ai:爱矮挨哎艾
an:安按暗岸案俺
ang:昂
ao:奥傲熬
ba:八吧把爸巴拔罢霸
bai:白百摆拜败
ban:半办班般板版搬伴扮
bang:帮棒邦榜绑
bao:包报保宝抱饱暴爆薄
bei:北被备背杯倍贝悲辈
ben:本奔笨
beng:蹦
bi:比必笔闭鼻币毕避壁逼彼碧
bian:边变便遍编辨
biao:表标
bie:别憋
bin:宾滨
bing:并病兵冰饼
bo:波博播伯玻剥泊
bu:不部步布补捕簿
cai:才采菜彩财猜裁
can:参餐残惨灿
cang:藏仓苍
cao:草操曹槽
ce:测策册侧
ceng:层曾蹭
cha:查差茶插叉察
chai:拆柴
chan:产缠馋颤铲
chang:长常场唱厂尝偿肠畅
chao:超朝吵炒潮抄
che:车彻撤扯
chen:陈沉晨尘臣趁
cheng:成城程称承诚乘惩撑
chi:吃持迟池尺齿翅赤耻
chong:冲充虫崇宠
chou:抽愁丑臭筹
chu:出处初除础触楚厨储
chuan:传船穿喘串
chuang:创窗床闯
chui:吹垂锤
chun:春纯唇
ci:次词此刺瓷磁辞
cong:从聪丛葱
cu:粗促醋
cui:催脆翠
cun:存村寸
cuo:错措搓
da:大打达答搭
dai:带代待袋贷戴呆
dan:但单担蛋淡弹胆旦诞
dang:当党挡档
dao:到道倒岛导刀盗稻
de:的得
deng:等灯登凳
di:地第低底弟敌递帝滴迪
dian:点电店典垫殿
diao:掉调钓吊雕
die:爹跌叠蝶
ding:定顶订钉盯
diu:丢
dong:动东冬懂洞冻栋
dou:都斗豆抖逗兜
du:读度独毒渡杜肚堵赌
duan:断短段端锻
dui:对队堆
dun:顿蹲盾吨
duo:多朵躲夺惰
e:饿额恶鹅俄
en:恩
er:二而儿耳尔
fa:发法罚乏伐
fan:反饭范犯翻烦繁凡返贩
fang:方放房防访仿芳
fei:飞非费肥废肺
fen:分份粉奋愤纷芬
feng:风封疯峰丰缝奉凤
fo:佛
fou:否
fu:父副服复福富付负夫妇附府幅符浮扶腐辅赴腹肤俯斧傅
gai:该改概盖钙
gan:干感敢赶甘杆肝
gang:刚钢港岗纲
gao:高告搞稿糕膏
ge:个各哥歌格隔割阁革鸽
gei:给
gen:跟根
geng:更耕
gong:工公共功供攻宫弓恭巩拱
gou:够狗构购沟钩勾
gu:古故顾谷姑鼓骨固估孤股雇
gua:挂瓜刮
guai:怪乖拐
guan:关管观官馆惯冠罐贯灌
guang:光广逛
gui:贵归鬼柜规瑰轨跪
gun:滚棍
guo:国过果锅裹
ha:哈
hai:还海害孩嗨
han:汉喊含寒汗旱韩函
hang:航杭
hao:好号耗豪毫浩
he:和合河何喝核盒荷贺赫
hei:黑嘿
hen:很恨狠痕
heng:横恒衡
hong:红洪轰宏虹哄
hou:后候厚猴吼喉
hu:户呼湖虎互护忽胡壶糊
hua:话化花画划华滑
huai:坏怀
huan:换欢环缓患幻唤
huang:黄皇慌荒晃
hui:会回灰挥辉毁悔惠汇绘徽
hun:混婚魂昏
huo:火活或货获伙祸惑
ji:几及机记计级集技急基己即济季既继击鸡极激迹肌饥籍忌纪剂吉脊祭
jia:家加价假架甲佳夹嫁嘉驾
jian:见间件建减简检坚尖肩兼剑健舰键渐鉴践
jiang:将讲江降奖酱
jiao:叫交教觉较角脚焦骄搅缴
jie:界接节解姐街结借戒届洁杰截
jin:进今金近紧尽仅禁劲锦津斤筋
jing:经精静京景警境镜竞净敬惊井颈
jiong:窘
jiu:就九久酒旧救究舅纠
ju:局举句具剧据居聚拒距菊橘巨
juan:卷捐倦娟
jue:决绝掘爵
jun:军均君俊菌郡
ka:卡咖
kai:开凯慨
kan:看砍刊堪
kang:康抗扛
kao:考靠烤
ke:可课科刻客克渴颗壳咳
ken:肯恳啃
keng:坑
kong:空控恐孔
kou:口扣寇
ku:苦哭库裤酷枯
kua:跨夸垮
kuai:快块筷
kuan:宽款
kuang:况狂矿框
kui:亏愧溃葵
kun:困昆捆
kuo:扩括阔
la:拉啦辣蜡垃
lai:来赖莱
lan:蓝兰栏烂懒览揽
lang:浪狼郎朗廊
lao:老劳牢捞涝
le:了乐
lei:累类泪雷蕾
leng:冷愣
li:里理力立利离例李礼历丽粒厉励梨璃
lia:俩
lian:连联脸练链恋廉莲怜
liang:两量亮凉良粮梁辆
liao:聊料疗辽
lie:列烈裂猎劣
lin:林临邻淋琳
ling:领令零灵另铃龄岭
liu:六流刘留柳溜
long:龙隆笼聋
lou:楼漏搂
lu:路录陆露炉鲁鹿禄
lv:绿律旅率铝虑履
luan:乱卵
lun:论轮伦
luo:落罗洛络裸骆
ma:吗妈马麻骂码嘛
mai:买卖麦迈埋脉
man:满慢漫蛮瞒
mang:忙盲茫芒
mao:毛猫帽冒贸矛茂
me:么
mei:没美每妹梅媒煤眉霉
men:们门闷
meng:梦猛蒙盟萌
mi:米密迷秘蜜谜眯
mian:面棉免眠勉绵
miao:秒苗妙描瞄
mie:灭蔑
min:民敏
ming:明名命鸣铭
miu:谬
mo:摸模磨末莫默墨魔漠膜
mou:某谋
mu:木目母幕牧慕墓亩
na:那拿哪纳娜钠
nai:奶耐乃奈
nan:男难南
nang:囊
nao:脑闹恼
ne:呢
nei:内
nen:嫩
neng:能
ni:你尼泥逆腻拟匿
nian:年念粘
niang:娘
niao:鸟尿
nie:捏涅
nin:您
ning:宁凝
niu:牛扭纽
nong:农弄浓
nu:怒努奴
nv:女
nuan:暖
nuo:诺挪
o:哦
ou:欧偶呕
pa:怕爬趴帕
pai:排派拍牌
pan:盘判盼攀
pang:旁胖庞
pao:跑泡炮抛
pei:陪配培赔佩
pen:盆喷
peng:朋碰棚捧膨
pi:批皮匹脾僻屁
pian:片篇偏骗
piao:票飘漂
pin:品拼贫频
ping:平评瓶凭苹
po:破婆迫坡泼
pu:普铺扑谱朴瀑
qi:起其期七气汽器齐奇骑棋旗企弃妻欺漆
qia:恰掐
qian:前钱千浅签欠牵歉谦迁潜
qiang:强抢墙枪腔
qiao:桥巧敲悄瞧侨
qie:且切窃茄
qin:亲侵勤琴秦禽
qing:请青清情轻晴庆倾
qiong:穷琼
qiu:求球秋丘
qu:去区取曲趣屈驱渠
quan:全权劝圈泉拳券
que:却确缺雀鹊
qun:群裙
ran:然染燃
rang:让嚷
rao:绕扰
re:热惹
ren:人任认仁忍刃韧
reng:扔仍
ri:日
rong:容荣融溶绒
rou:肉柔揉
ru:如入乳儒
ruan:软
rui:锐瑞
run:润
ruo:若弱
sa:撒洒
sai:赛塞腮
san:三散伞
sang:桑嗓丧
sao:扫嫂
se:色涩瑟
sen:森
sha:沙杀傻啥纱
shai:晒
shan:山善闪衫扇珊删
shang:上商伤尚赏
shao:少烧稍勺哨绍
she:社设射舍蛇舌涉奢
shei:谁
shen:身深神什审甚伸慎肾渗
sheng:生声省胜升盛剩圣绳
shi:是时事使十世市识师始式示视食石试失史士势适室湿诗施氏释驶拾
shou:手受收首守售寿瘦
shu:书数树属术输舒熟束述叔蔬鼠
shua:刷耍
shuai:帅摔衰甩
shuan:栓
shuang:双霜爽
shui:水睡税
shun:顺瞬
shuo:说硕
si:四司思死私似斯丝寺撕
song:送松宋颂
sou:搜艘
su:素速诉苏俗宿塑
suan:算酸
sui:岁随虽碎遂穗
sun:损孙笋
suo:所缩锁索
ta:他她它塔踏塌
tai:太台态抬泰胎
tan:谈探叹摊贪坦滩
tang:唐糖堂躺汤趟
tao:套逃桃讨淘涛陶
te:特
teng:疼腾藤
ti:体提题替踢梯啼
tian:天田填甜添舔
tiao:条跳挑
tie:铁贴帖
ting:听停厅庭挺艇
tong:同通统痛童铜筒桶
tou:头投偷透
tu:图土突途徒吐兔涂
tuan:团
tui:推退腿褪
tun:吞屯
tuo:脱托拖妥驼
wa:挖娃瓦袜哇
wai:外歪
wan:完万晚玩碗弯湾挽
wang:王往望忘网亡妄旺
wei:为位未委围维威微味卫胃伟违尾慰唯
wen:问文闻温稳吻纹
weng:翁
wo:我握窝卧
wu:无五物务午武舞屋误悟雾污乌吴
xi:西希系喜细习洗息戏吸惜稀溪席袭熄
xia:下夏吓虾瞎峡侠
xian:先现线显险限县鲜闲献陷仙掀弦
xiang:想向相象像香乡箱响详祥巷
xiao:小笑校消效销孝宵萧晓
xie:些写谢鞋协斜卸泄屑蟹
xin:心新信欣辛薪芯
xing:行姓星形性兴醒幸刑型杏
xiong:兄胸熊凶雄
xiu:修秀休袖绣羞
xu:许需续须序虚绪徐叙蓄
xuan:选宣悬旋玄
xue:学雪血穴削
xun:寻训迅讯巡循
ya:压呀牙亚雅鸭哑岩
yan:眼言严研烟盐演验燕延沿颜厌宴炎
yang:样阳养洋杨扬羊仰氧痒
yao:要药咬摇腰邀遥耀
ye:也业夜叶页野爷液
yi:一以已亿意易义议医依移疑遗宜仪乙艺益译异翼
yin:因音引印阴饮隐姻
ying:应英影营迎硬赢映婴鹰
yo:哟
yong:用永勇拥泳涌
you:有又由友油游右优邮犹悠
yu:于与语雨育鱼玉遇预余宇羽愈欲渔愉
yuan:元原远院员园愿圆源缘怨
yue:月越约阅跃岳
yun:运云允匀孕晕
za:杂砸咋
zai:在再载灾栽
zan:暂赞咱
zang:脏葬
zao:早造遭糟燥灶澡
ze:则责择泽
zei:贼
zen:怎
zeng:增赠憎
zha:炸扎渣眨榨闸
zhai:摘窄债宅寨
zhan:站占战展盏沾斩崭
zhang:张章掌涨账障丈帐胀
zhao:找照招罩兆召赵
zhe:这着者折哲浙遮
zhen:真阵针镇振震珍诊枕
zheng:正整争政证征症挣蒸
zhi:只之知制直指纸支志治致质至值职止置智织执植殖枝肢汁
zhong:中种重终众钟忠肿仲
zhou:周州洲粥轴宙昼皱
zhu:主住注猪助竹筑祝逐煮珠株柱嘱
zhua:抓爪
zhuan:转专砖赚撰
zhuang:装状壮撞庄妆
zhui:追坠锥
zhun:准
zhuo:桌捉卓浊拙
zi:子自字资紫姿滋仔咨
zong:总纵宗综棕踪
zou:走奏揍
zu:组族足祖租阻卒
zui:最嘴醉罪
zun:尊遵
zuo:作做坐左座昨
`

var (
	hanziPinyin  = mustParsePinyinGroups(pinyinGroups)
	phrasePinyin = map[string][]string{
		"音乐":  {"yin", "yue"},
		"快乐":  {"kuai", "le"},
		"乐器":  {"yue", "qi"},
		"乐队":  {"yue", "dui"},
		"银行":  {"yin", "hang"},
		"行业":  {"hang", "ye"},
		"行走":  {"xing", "zou"},
		"行为":  {"xing", "wei"},
		"行动":  {"xing", "dong"},
		"流行":  {"liu", "xing"},
		"旅行":  {"lv", "xing"},
		"行人":  {"xing", "ren"},
		"长大":  {"zhang", "da"},
		"成长":  {"cheng", "zhang"},
		"长城":  {"chang", "cheng"},
		"长度":  {"chang", "du"},
		"生长":  {"sheng", "zhang"},
		"校长":  {"xiao", "zhang"},
		"家长":  {"jia", "zhang"},
		"重要":  {"zhong", "yao"},
		"重庆":  {"chong", "qing"},
		"重复":  {"chong", "fu"},
		"重新":  {"chong", "xin"},
		"重量":  {"zhong", "liang"},
		"重心":  {"zhong", "xin"},
		"还是":  {"hai", "shi"},
		"还有":  {"hai", "you"},
		"归还":  {"gui", "huan"},
		"还书":  {"huan", "shu"},
		"还款":  {"huan", "kuan"},
		"角色":  {"jue", "se"},
		"觉得":  {"jue", "de"},
		"睡觉":  {"shui", "jiao"},
		"感觉":  {"gan", "jue"},
		"了解":  {"liao", "jie"},
		"为了":  {"wei", "le"},
		"为什么": {"wei", "shen", "me"},
		"因为":  {"yin", "wei"},
		"以为":  {"yi", "wei"},
		"作为":  {"zuo", "wei"},
		"什么":  {"shen", "me"},
		"怎么":  {"zen", "me"},
		"这么":  {"zhe", "me"},
		"那么":  {"na", "me"},
		"多么":  {"duo", "me"},
		"头发":  {"tou", "fa"},
		"数学":  {"shu", "xue"},
		"数字":  {"shu", "zi"},
		"传记":  {"zhuan", "ji"},
		"着火":  {"zhao", "huo"},
		"得到":  {"de", "dao"},
		"地方":  {"di", "fang"},
		"地下":  {"di", "xia"},
		"地球":  {"di", "qiu"},
		"可以":  {"ke", "yi"},
		"一个":  {"yi", "ge"},
		"一起":  {"yi", "qi"},
		"一样":  {"yi", "yang"},
		"不是":  {"bu", "shi"},
		"不要":  {"bu", "yao"},
		"不能":  {"bu", "neng"},
		"不会":  {"bu", "hui"},
		"不错":  {"bu", "cuo"},
		"知道":  {"zhi", "dao"},
		"时候":  {"shi", "hou"},
		"现在":  {"xian", "zai"},
		"高兴":  {"gao", "xing"},
		"喜欢":  {"xi", "huan"},
		"谢谢":  {"xie", "xie"},
		"再见":  {"zai", "jian"},
		"晚安":  {"wan", "an"},
		"早上":  {"zao", "shang"},
		"中午":  {"zhong", "wu"},
		"下午":  {"xia", "wu"},
		"晚上":  {"wan", "shang"},
		"工作":  {"gong", "zuo"},
		"吃饭":  {"chi", "fan"},
		"喝水":  {"he", "shui"},
		"学习":  {"xue", "xi"},
		"天气":  {"tian", "qi"},
		"今天":  {"jin", "tian"},
		"明天":  {"ming", "tian"},
		"昨天":  {"zuo", "tian"},
		"中国":  {"zhong", "guo"},
		"朋友":  {"peng", "you"},
		"没有":  {"mei", "you"},
		"也许":  {"ye", "xu"},
		"简单":  {"jian", "dan"},
		"电脑":  {"dian", "nao"},
		"手机":  {"shou", "ji"},
	}
	maxPhraseRunes = 3
)

func mustParsePinyinGroups(groups string) map[rune]string {
	table := make(map[rune]string, 1024)
	for _, line := range strings.Split(groups, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			panic("textplay: malformed pinyin group: " + line)
		}
		syllable := line[:colon]
		for _, r := range line[colon+1:] {
			if !isHan(r) {
				panic("textplay: non-Hanzi in pinyin table: " + string(r))
			}
			if existing, ok := table[r]; ok && existing != syllable {
				panic("textplay: duplicate Hanzi pinyin mapping: " + string(r))
			}
			table[r] = syllable
		}
	}
	return table
}

func isHan(r rune) bool {
	return unicode.Is(unicode.Han, r)
}

// pinyinUnit is one emitted rune or Hanzi with its resolved toneless pinyin.
// Text is always one rune for Hanzi units and one rune for non-Hanzi units,
// which keeps byte/rune alignment simple while preserving every original
// character.
type pinyinUnit struct {
	text    string
	pinyin  string
	isHanzi bool
}

// pinyinUnits walks the input rune by rune, applying the small phrase
// override table (longest phrase first) before single-character lookup.
func pinyinUnits(input string) []pinyinUnit {
	runes := []rune(input)
	units := make([]pinyinUnit, 0, len(runes))
	for index := 0; index < len(runes); {
		r := runes[index]
		if !isHan(r) {
			units = append(units, pinyinUnit{text: string(r)})
			index++
			continue
		}
		matched := false
		maxLen := maxPhraseRunes
		if remaining := len(runes) - index; remaining < maxLen {
			maxLen = remaining
		}
		for length := maxLen; length >= 2; length-- {
			candidate := string(runes[index : index+length])
			if pinyins, ok := phrasePinyin[candidate]; ok && len(pinyins) == length {
				for offset := 0; offset < length; offset++ {
					units = append(units, pinyinUnit{
						text: string(runes[index+offset]), pinyin: pinyins[offset], isHanzi: true,
					})
				}
				index += length
				matched = true
				break
			}
		}
		if matched {
			continue
		}
		units = append(units, pinyinUnit{text: string(r), pinyin: hanziPinyin[r], isHanzi: true})
		index++
	}
	return units
}

// countHanzi reports the total Hanzi runes in the input.
func countHanzi(input string) int {
	total := 0
	for _, r := range input {
		if isHan(r) {
			total++
		}
	}
	return total
}

// utf8RuneCount is a tiny helper used by tests and length diagnostics.
func utf8RuneCount(input string) int { return utf8.RuneCountInString(input) }
