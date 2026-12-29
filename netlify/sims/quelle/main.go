// Rechner für die Upgrade-Sims von NexLoot: liest einen Auftrag (JSON) von der Standardeingabe, tauscht Item für Item aus und
// schreibt das Ergebnis (JSON) auf die Standardausgabe. Fortschritt als Zeilen "P 0.42" auf der Fehlerausgabe.
// Gerechnet wird mit WoWSims Forever (https://github.com/wowsims/forever, MIT License).
package main

import (
	"bytes"
	"compress/zlib"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/wowsims/forever/assets/database"
	"github.com/wowsims/forever/sim"
	"github.com/wowsims/forever/sim/core"
	"github.com/wowsims/forever/sim/core/proto"
	"google.golang.org/protobuf/encoding/protojson"
	googleProto "google.golang.org/protobuf/proto"
)

const version = 1 // Stand des Rechners: hochzählen, wenn sich Zahlen ändern (neue Items, neue Werte)

//go:embed builds.json
var buildsRaw []byte

//go:embed baum.json
var treesRaw []byte

type build struct {
	Key     string          `json:"k"`
	Class   string          `json:"c"`
	Page    string          `json:"p"`
	Talents string          `json:"t"`
	Points  [3]int          `json:"d"`
	S       json.RawMessage `json:"s"`
}

type input struct {
	Class   string `json:"c"` // PALADIN
	Points  string `json:"t"` // 17/34/0#00/1ff (nur die Verteilung)
	Gear    string `json:"g"` // Platz:Item:Verzauberung:Itemlevel:Seltenheit[:Zufallswert],...
	Build   string `json:"b"` // feste Spielweise, leer = nach den Talenten
	Race    string `json:"r"` // orc, undead ...
	Talents string `json:"o"` // eigene Talente
	Fight   struct {
		Seconds int   `json:"d"`
		Targets int   `json:"n"`
		Buffs   *bool `json:"b"`
		Cons    *bool `json:"c"`
	} `json:"f"`
	Limit float64 `json:"max"` // höchstens so viele Sekunden
	Seed  int64   `json:"seed"`
	Probe []int32 `json:"probe"` // nur zum Prüfen: nur diese Items
}

type output struct {
	V    int               `json:"v"`
	Err  string            `json:"err,omitempty"`
	B    string            `json:"b,omitempty"`   // Spielweise
	R    string            `json:"r,omitempty"`   // Rasse
	O    bool              `json:"o,omitempty"`   // mit eigenen Talenten
	D    float64           `json:"d"`             // DPS
	E    float64           `json:"e"`             // Fehler dazu
	N    int               `json:"n"`             // gerechnete Varianten
	K    int               `json:"k"`             // geprüfte Raid-Items
	G    map[string]string `json:"g,omitempty"`   // Platz -> Name des getragenen Items
	U    [][]any           `json:"u"`             // [Item, Platz, Plus] oder [Item, Platz, Plus, zweites Item]
	S    []setOut          `json:"s,omitempty"`   // Sets: mehrere Teile zusammen
	X    []int32           `json:"x,omitempty"`   // getragen, aber dem Rechner unbekannt
	Bad  []int32           `json:"bad,omitempty"` // Raid-Items, die der Rechner nicht rechnen konnte
	Link string            `json:"l,omitempty"`   // WoWSims-Seite mit diesem Charakter
	Top  []topOut          `json:"top,omitempty"` // die drei besten, mit Namen (für die Mitteilung)
	Sek  float64           `json:"sek"`
	Its  int64             `json:"its"`
	Full [][]any           `json:"full,omitempty"` // nur mit NX_FULL: alle Items mit Fehler
}
type setOut struct {
	Name  string  `json:"n"`
	Count int     `json:"t"` // so viele Teile trägt man dann
	Plus  float64 `json:"p"`
	Items []int32 `json:"i"` // die neuen Teile
}
type topOut struct {
	Name string  `json:"n"`
	Boss string  `json:"b"`
	Plus float64 `json:"p"`
}

// So heißt der Kampf im Spiel, wenn das Item von einem NPC mit anderem Namen kommt.
var kampf = map[string]string{"Sylvestris Dusksong": "Sylvestris and Stormwraith", "Vaelorian": "Time-Lost Battalion", "Anara Chillwind": "Priestess of the Eclipse",
	"Elder Minderel": "The Restoration of Ala'ro", "Kathris": "Kathris the Haunted", "Valdrus Blackthorne": "The Wild King"}

// Items unter dieser Schwelle zählen nicht als Upgrade.
const minPlus = 2.0

var slotOf = map[int]int{1: 0, 2: 1, 3: 2, 15: 3, 5: 4, 9: 5, 10: 6, 6: 7, 7: 8, 8: 9, 11: 10, 12: 11, 13: 12, 14: 13, 16: 14, 17: 15, 18: 16}

var races = map[string]proto.Race{"orc": proto.Race_RaceOrc, "undead": proto.Race_RaceUndead, "tauren": proto.Race_RaceTauren, "troll": proto.Race_RaceTroll, "windshaper": proto.Race_RaceWindshaperSkyborne,
	"human": proto.Race_RaceHuman, "dwarf": proto.Race_RaceDwarf, "nightelf": proto.Race_RaceNightElf, "gnome": proto.Race_RaceGnome, "highorder": proto.Race_RaceHighOrderSkyborne}
var horde = []proto.Race{proto.Race_RaceOrc, proto.Race_RaceUndead, proto.Race_RaceTauren, proto.Race_RaceTroll, proto.Race_RaceWindshaperSkyborne, proto.Race_RaceBloodElf}

// Die Raids, deren Beute geprüft wird.
var raids = map[int32]bool{16597: true, 2159: true, 16871: true}

type fail struct{ code string }

func (f fail) Error() string { return f.code }

type gearSet = core.EquipmentSpec

// ---------------------------------------------------------------- Einstellungen

func pickBuild(all []build, in *input, twoHand, dagger bool) (*build, error) {
	if in.Build != "" {
		for i := range all {
			if all[i].Key == in.Build && all[i].Class == in.Class {
				return &all[i], nil
			}
		}
		return nil, fail{"build"}
	}
	var p [3]int
	a := strings.Split(strings.SplitN(in.Points, "#", 2)[0], "/")
	if len(a) != 3 {
		return nil, fail{"talente"}
	}
	for i := range p {
		v, err := strconv.Atoi(strings.TrimSpace(a[i]))
		if err != nil {
			return nil, fail{"talente"}
		}
		p[i] = v
	}
	main := func(d [3]int) int {
		m := 0
		for i := 1; i < 3; i++ {
			if d[i] > d[m] {
				m = i
			}
		}
		return m
	}
	var best *build
	bestD := math.MaxInt
	for i := range all {
		b := &all[i]
		if b.Class != in.Class || main(b.Points) != main(p) {
			continue
		}
		if b.Key == "fury" && twoHand || b.Key == "fury2h" && !twoHand {
			continue
		}
		if b.Key == "cbs" && !dagger || (b.Key == "css" || b.Key == "cven") && dagger {
			continue
		}
		d := 0
		for t := range p {
			d += max(p[t]-b.Points[t], b.Points[t]-p[t])
		}
		if d < bestD {
			best, bestD = b, d
		}
	}
	if best == nil {
		return nil, fail{"build"}
	}
	return best, nil
}

var talentRe = regexp.MustCompile(`^[0-5]{0,30}(-[0-5]{0,30}){0,2}$`)

func checkTalents(class, t string) bool {
	if !talentRe.MatchString(t) {
		return false
	}
	var trees map[string][]string
	if json.Unmarshal(treesRaw, &trees) != nil {
		return false
	}
	sum := 0
	for i, s := range strings.Split(t, "-") {
		m := trees[class]
		if i >= len(m) || len(s) > len(m[i]) {
			return false
		}
		for k := range s {
			if s[k] > m[i][k] {
				return false
			}
			sum += int(s[k] - '0')
		}
	}
	return sum > 0 && sum <= 51
}

func parseGear(s string, out *output) *proto.EquipmentSpec {
	e := &proto.EquipmentSpec{}
	for range 17 {
		e.Items = append(e.Items, &proto.ItemSpec{})
	}
	for _, p := range strings.Split(s, ",") {
		a := strings.Split(p, ":")
		if len(a) < 5 {
			continue
		}
		n := make([]int, len(a))
		for i := range a {
			n[i], _ = strconv.Atoi(a[i])
		}
		slot, ok := slotOf[n[0]]
		if !ok || n[1] <= 0 {
			continue
		}
		id := int32(n[1])
		if core.GetItemByID(id) == nil {
			out.X = append(out.X, id)
			continue
		}
		x := &proto.ItemSpec{Id: id}
		if len(n) > 5 && n[5] != 0 {
			x.RandomSuffix = int32(n[5])
			if !try(func() { core.NewItem(core.ItemSpec{ID: id, RandomSuffix: x.RandomSuffix}) }) {
				x.RandomSuffix = 0
			}
		}
		if n[2] > 0 && core.EnchantAppliesToItem(int32(n[2]), core.NewItem(core.ItemSpec{ID: id})) {
			x.Enchant = int32(n[2])
		}
		e.Items[slot] = x
	}
	return e
}

func try(f func()) (ok bool) {
	defer func() { ok = recover() == nil }()
	f()
	return
}

// ---------------------------------------------------------------- Welche Items kommen in Frage?

type cand struct {
	id      int32
	partner int32
	slot    int // wo das Item landet
	gear    gearSet
}

type gen struct {
	class proto.Class
	spec  proto.Spec
	dw    bool
	horde bool
	base  gearSet
	worn  [17]core.Item
	pool  []core.Item
	boss  map[int32]string
	build string
}

func canEquip(it core.Item, class proto.Class, spec proto.Spec, slot int) bool {
	switch it.Type {
	case proto.ItemType_ItemTypeFinger, proto.ItemType_ItemTypeTrinket, proto.ItemType_ItemTypeNeck, proto.ItemType_ItemTypeBack:
		return true
	case proto.ItemType_ItemTypeWeapon:
		w, ok := core.ClassWeaponTypeCapabilities[class][it.WeaponType]
		if !ok {
			return false
		}
		if (it.HandType == proto.HandType_HandTypeOffHand || it.HandType == proto.HandType_HandTypeOneHand && slot == 15) && it.WeaponType != proto.WeaponType_WeaponTypeShield && it.WeaponType != proto.WeaponType_WeaponTypeOffHand && !core.SpecCanDualWieldCapabilities[spec] {
			return false
		}
		return it.HandType != proto.HandType_HandTypeTwoHand || w.CanUseTwoHand && slot == 14
	case proto.ItemType_ItemTypeRanged:
		return slices.Contains(core.ClassRangedWeaponTypeCapabilities[class], it.RangedWeaponType)
	}
	a := core.ClassArmorTypeCapabilities[class]
	return len(a) > 0 && a[0] >= it.ArmorType
}

func excludes(a, b core.Item) bool {
	return b.ID != 0 && (a.Unique && a.ID == b.ID || a.LimitCategory != 0 && a.LimitCategory == b.LimitCategory && a.LimitQuantity <= 1)
}

// Das Item an diesem Platz: die Verzauberung des Platzes bleibt, wenn sie passt.
func (g *gen) put(slot int, it core.Item) core.ItemSpec {
	s := core.ItemSpec{ID: it.ID}
	e := g.base[slot].Enchant
	if e == 0 && slot == 15 && it.WeaponType != proto.WeaponType_WeaponTypeOffHand { // (zweite Waffe neu: Verzauberung wie in der Haupthand)
		if g.base[15].ID == 0 {
			e = g.base[14].Enchant
		}
	}
	if e != 0 && core.EnchantAppliesToItem(e, it) {
		s.Enchant = e
	}
	return s
}

func (g *gen) limit(gear gearSet, it core.Item) bool {
	if it.LimitCategory == 0 {
		return true
	}
	n := int32(0)
	for _, s := range gear {
		if s.ID != 0 {
			if w := core.GetItemByID(s.ID); w != nil && w.LimitCategory == it.LimitCategory {
				n++
			}
		}
	}
	return n <= max(it.LimitQuantity, 1)
}

func (g *gen) twoHand() bool { return g.worn[14].HandType == proto.HandType_HandTypeTwoHand }

// Jedes Item einzeln, an jedem Platz, an den es passt.
func (g *gen) singles() []cand {
	var out []cand
	for _, it := range g.pool {
		if slices.ContainsFunc(g.base[:], func(s core.ItemSpec) bool { return s.ID == it.ID }) {
			continue
		}
		for _, sl := range core.EligibleSlotsForItem(&it) {
			slot := int(sl)
			if !canEquip(it, g.class, g.spec, slot) {
				continue
			}
			gear := g.base
			switch slot {
			case 14, 15:
				if it.HandType == proto.HandType_HandTypeTwoHand {
					if g.dw && !g.twoHand() && (g.build == "fury" || strings.HasPrefix(g.build, "sub") || g.class == proto.Class_ClassRogue) {
						continue // andere Spielweise
					}
					gear[14] = g.put(14, it)
					gear[15] = core.ItemSpec{}
					out = append(out, cand{id: it.ID, slot: 14, gear: gear})
					continue
				}
				if g.twoHand() {
					continue // eigener Vergleich: pairs
				}
				other := 29 - slot
				if !excludes(it, g.worn[other]) {
					gear[slot] = g.put(slot, it)
					if g.limit(gear, it) {
						out = append(out, cand{id: it.ID, slot: slot, gear: gear})
					}
				}
				// die bisherige Waffe wandert in die andere Hand
				if moved := g.worn[slot]; g.dw && moved.ID != 0 && moved.HandType == proto.HandType_HandTypeOneHand && canEquip(moved, g.class, g.spec, other) && !excludes(it, moved) {
					gear = g.base
					gear[slot] = g.put(slot, it)
					gear[other] = g.base[slot]
					if g.limit(gear, it) {
						out = append(out, cand{id: it.ID, slot: slot, gear: gear})
					}
				}
			case 10, 11, 12, 13:
				if excludes(it, g.worn[[]int{11, 10, 13, 12}[slot-10]]) {
					continue
				}
				gear[slot] = g.put(slot, it)
				if g.limit(gear, it) {
					out = append(out, cand{id: it.ID, slot: slot, gear: gear})
				}
			default:
				gear[slot] = g.put(slot, it)
				if g.limit(gear, it) {
					out = append(out, cand{id: it.ID, slot: slot, gear: gear})
				}
			}
		}
	}
	return out
}

// Wer eine Zweihandwaffe trägt, braucht für eine Einhandwaffe auch etwas für die andere Hand.
func (g *gen) hands() (mh, oh []core.Item) {
	if !g.twoHand() {
		return
	}
	switch g.build {
	case "fury2h", "arms", "ret", "reths", "enh", "svw":
		return // spielen immer mit Zweihandwaffe
	}
	for _, it := range g.pool {
		if it.Type != proto.ItemType_ItemTypeWeapon || it.HandType == proto.HandType_HandTypeTwoHand {
			continue
		}
		for _, sl := range core.EligibleSlotsForItem(&it) {
			if !canEquip(it, g.class, g.spec, int(sl)) {
				continue
			}
			if int(sl) == 14 {
				mh = append(mh, it)
			} else {
				oh = append(oh, it)
			}
		}
	}
	return
}

func (g *gen) pair(m, o core.Item) gearSet {
	gear := g.base
	gear[14] = g.put(14, m)
	gear[15] = core.ItemSpec{}
	if o.ID != 0 {
		gear[15] = g.put(15, o)
		if gear[15].Enchant == 0 && o.WeaponType != proto.WeaponType_WeaponTypeOffHand && core.EnchantAppliesToItem(g.base[14].Enchant, o) {
			gear[15].Enchant = g.base[14].Enchant
		}
	}
	return gear
}

// ---------------------------------------------------------------- Rechnen

type lane struct {
	cand
	vals []float64
	done bool // genau genug oder ausgeschieden
	out  bool // ausgeschieden
	err  string
	want float64 // gewünschte Genauigkeit
}

type runner struct {
	req     func(gearSet) *proto.RaidSimRequest
	seed    int64
	base    *lane
	lanes   []*lane
	workers int
	its     int64
	mu      sync.Mutex
	from    float64 // Anteil am Fortschritt, den dieser Abschnitt hat
	to      float64
	end     time.Time
	tick    time.Time
}

func (r *runner) run(l *lane, n int) {
	from := len(l.vals)
	if from >= n || l.err != "" {
		return
	}
	q := r.req(l.gear)
	q.SimOptions = &proto.SimOptions{Iterations: int32(n - from), RandomSeed: r.seed + int64(from), SaveAllValues: true, UseLabeledRands: true}
	res := core.RunRaidSim(q)
	if res.Error != nil {
		l.err = res.Error.Message
		return
	}
	v := res.RaidMetrics.Dps.AllValues
	if len(v) != n-from {
		l.err = "Anzahl"
		return
	}
	l.vals = append(l.vals, v...)
}

// alle übergebenen Varianten bis n Durchläufe, verteilt auf die Kerne; meldet den Fortschritt zwischen a und b
func (r *runner) upto(ls []*lane, n int, a, b float64) {
	todo := []*lane{r.base}
	todo = append(todo, ls...)
	total, done := 0, 0
	for _, l := range todo {
		total += max(0, n-len(l.vals))
	}
	ch := make(chan *lane)
	var wg sync.WaitGroup
	for range r.workers {
		wg.Go(func() {
			for l := range ch {
				k := max(0, n-len(l.vals))
				r.run(l, n)
				r.mu.Lock()
				done += k
				r.its += int64(k)
				if total > 0 && time.Since(r.tick) > 700*time.Millisecond {
					r.tick = time.Now()
					fmt.Fprintf(os.Stderr, "P %.3f\n", a+(b-a)*float64(done)/float64(total))
				}
				r.mu.Unlock()
			}
		})
	}
	for _, l := range todo {
		ch <- l
	}
	close(ch)
	wg.Wait()
}

// Mittel und Fehler des Unterschieds zur Grundausrüstung über die gemeinsamen Durchläufe
func (r *runner) diff(l *lane) (float64, float64) {
	n := min(len(l.vals), len(r.base.vals))
	if n < 2 {
		return 0, math.Inf(1)
	}
	s, q := 0.0, 0.0
	for i := range n {
		d := l.vals[i] - r.base.vals[i]
		s += d
		q += d * d
	}
	m := s / float64(n)
	return m, math.Sqrt(math.Max(0, q/float64(n)-m*m) / float64(n-1))
}

var stages = []int{40, 100, 200, 400, 800, 1600}

// Rechnet alle Varianten stufenweise: Aussichtslose scheiden früh aus, die besten werden am genauesten gerechnet.
func (r *runner) solve(a, b float64) {
	for si, n := range stages {
		live := core.FilterSlice(r.lanes, func(l *lane) bool { return !l.done && l.err == "" })
		if len(live) == 0 || si > 0 && time.Now().After(r.end) {
			break
		}
		w := []float64{0, 0.22, 0.4, 0.56, 0.74, 0.9, 1}
		r.upto(live, n, a+(b-a)*w[si], a+(b-a)*w[si+1])
		best := map[int32]*lane{} // je Item der bessere Platz
		for _, l := range live {
			if l.err != "" {
				continue
			}
			d, _ := r.diff(l)
			if o := best[l.id]; o == nil {
				best[l.id] = l
			} else if e, _ := r.diff(o); d > e {
				best[l.id] = l
			}
		}
		group := map[int][]*lane{}
		for _, l := range live {
			if l.err != "" {
				continue
			}
			d, se := r.diff(l)
			if d+3*se < minPlus { // kein Upgrade
				l.done, l.out = true, true
				continue
			}
			if o := best[l.id]; o != l {
				e, sf := r.diff(o)
				if e-d > 3*math.Hypot(se, sf) {
					l.done, l.out = true, true
					continue
				}
			}
			k := l.slot
			if k == 11 || k == 13 {
				k--
			}
			group[k] = append(group[k], l)
		}
		for _, g := range group {
			sort.Slice(g, func(i, j int) bool { x, _ := r.diff(g[i]); y, _ := r.diff(g[j]); return x > y })
			for i, l := range g {
				most := 400
				switch { // die besten je Platz am genauesten
				case i < 3:
					l.want, most = 0.6, 1600
				case i < 8:
					l.want, most = 1.0, 800
				default:
					l.want = 1.4
				}
				if _, se := r.diff(l); n >= 100 && se <= l.want || n >= most {
					l.done = true
				}
			}
		}
	}
}

func round1(x float64) float64 { return math.Round(x*10) / 10 }

func main() {
	start := time.Now()
	out := &output{V: version, U: [][]any{}}
	raw, err := io.ReadAll(os.Stdin)
	if err == nil {
		err = func() (err error) {
			defer func() {
				if p := recover(); p != nil {
					fmt.Fprintln(os.Stderr, "PANIK:", p)
					err = fail{"rechner"}
				}
			}()
			return work(raw, out, start)
		}()
	}
	if err != nil {
		out.Err = err.Error()
	}
	out.Sek = round1(time.Since(start).Seconds())
	b, _ := json.Marshal(out)
	fmt.Println(string(b))
}

func work(raw []byte, out *output, start time.Time) error {
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		return fail{"auftrag"}
	}
	sim.RegisterAll()
	var all []build
	if err := json.Unmarshal(buildsRaw, &all); err != nil {
		return err
	}
	gear := parseGear(in.Gear, out)
	worn := core.ProtoToEquipment(gear)
	n := 0
	out.G = map[string]string{}
	for i, it := range worn {
		if it.ID != 0 {
			n++
			out.G[strconv.Itoa(i)] = it.Name
		}
	}
	if n < 8 || worn[14].ID == 0 {
		return fail{"gear"}
	}
	if in.Build == "" && worn[15].WeaponType == proto.WeaponType_WeaponTypeShield && (in.Class == "WARRIOR" || in.Class == "PALADIN") {
		return fail{"tank"} // mit Schild unterwegs: spielt gerade als Tank
	}
	b, err := pickBuild(all, &in, worn[14].HandType == proto.HandType_HandTypeTwoHand, worn[14].WeaponType == proto.WeaponType_WeaponTypeDagger)
	if err != nil {
		return err
	}
	out.B = b.Key
	s := &proto.IndividualSimSettings{}
	if err := (protojson.UnmarshalOptions{DiscardUnknown: true}).Unmarshal(b.S, s); err != nil {
		return err
	}
	p := s.Player
	if in.Race != "" {
		if r, ok := races[in.Race]; ok && slices.Contains(core.ClassRaceCapabilities[p.Class], r) {
			p.Race = r
		}
	}
	for k, r := range races {
		if r == p.Race {
			out.R = k
		}
	}
	if in.Talents != "" {
		if !checkTalents(in.Class, in.Talents) {
			return fail{"eigene"}
		}
		p.TalentsString = in.Talents
		out.O = true
	}
	if in.Fight.Seconds > 0 {
		s.Encounter.Duration = float64(min(600, max(30, in.Fight.Seconds)))
	}
	for range min(10, in.Fight.Targets) - 1 {
		s.Encounter.Targets = append(s.Encounter.Targets, googleProto.Clone(s.Encounter.Targets[0]).(*proto.Target))
	}
	if in.Fight.Buffs != nil && !*in.Fight.Buffs {
		s.RaidBuffs, s.PartyBuffs, s.Debuffs, p.Buffs = &proto.RaidBuffs{}, &proto.PartyBuffs{}, &proto.Debuffs{}, &proto.IndividualBuffs{}
	}
	if in.Fight.Cons != nil && !*in.Fight.Cons {
		c := p.Consumables
		p.Consumables = &proto.ConsumesSpec{MhWeaponImbueId: c.GetMhWeaponImbueId(), OhWeaponImbueId: c.GetOhWeaponImbueId()} // (Gifte und Waffenverzauberungen der Klasse bleiben)
	}
	p.Equipment = gear
	if out.Link, err = link(s, b.Page); err != nil {
		return err
	}
	spec, err := core.PlayerProtoToSpecSafe(p)
	if err != nil {
		return err
	}
	g := &gen{class: p.Class, spec: spec, dw: core.SpecCanDualWieldCapabilities[spec], horde: slices.Contains(horde, p.Race), base: core.ProtoToEquipmentSpec(gear), build: b.Key, boss: map[int32]string{}}
	copy(g.worn[:], worn[:])
	g.fill(in.Probe)
	request := func(e gearSet) *proto.RaidSimRequest {
		pl := googleProto.Clone(p).(*proto.Player)
		pl.Equipment = &proto.EquipmentSpec{}
		for _, x := range e {
			pl.Equipment.Items = append(pl.Equipment.Items, &proto.ItemSpec{Id: x.ID, Enchant: x.Enchant, RandomSuffix: x.RandomSuffix})
		}
		imbues(pl.Consumables, e)
		raid := core.SinglePlayerRaidProto(pl, googleProto.Clone(s.PartyBuffs).(*proto.PartyBuffs), googleProto.Clone(s.RaidBuffs).(*proto.RaidBuffs), googleProto.Clone(s.Debuffs).(*proto.Debuffs))
		for len(raid.Parties) < 5 {
			raid.Parties = append(raid.Parties, &proto.Party{})
		}
		raid.Tanks = s.Tanks
		raid.TargetDummies = s.TargetDummies
		return &proto.RaidSimRequest{Raid: raid, Encounter: googleProto.Clone(s.Encounter).(*proto.Encounter), Type: proto.SimType_SimTypeIndividual}
	}
	seed := in.Seed
	if seed == 0 {
		seed = 20261229
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 600
	}
	r := &runner{req: request, seed: seed, workers: max(1, runtime.NumCPU()), end: start.Add(time.Duration(limit * float64(time.Second)))}
	r.base = &lane{cand: cand{gear: g.base}}
	r.run(r.base, 2)
	if r.base.err != "" {
		fmt.Fprintln(os.Stderr, "FEHLER:", r.base.err)
		return fail{"rechner"}
	}
	for _, c := range g.singles() {
		r.lanes = append(r.lanes, &lane{cand: c})
	}
	mh, oh := g.hands()
	if len(mh) > 0 && len(oh) > 0 {
		r.lanes = append(r.lanes, r.pairs(g, mh, oh)...)
	}
	r.solve(0.02, 0.86)
	out.N = len(r.lanes)
	// je Item die beste Variante
	type row struct {
		l     *lane
		d, se float64
	}
	best := map[int32]row{}
	bad := map[int32]bool{}
	for _, l := range r.lanes {
		if l.err != "" {
			fmt.Fprintln(os.Stderr, "ITEM", l.id, l.err)
			bad[l.id] = true
			continue
		}
		d, se := r.diff(l)
		if o, ok := best[l.id]; !ok || d > o.d {
			best[l.id] = row{l, d, se}
		}
	}
	for id := range bad {
		if _, ok := best[id]; !ok {
			out.Bad = append(out.Bad, id)
		}
	}
	slices.Sort(out.Bad)
	out.K = len(best)
	var rows []row
	for _, x := range best {
		rows = append(rows, x)
	}
	sort.Slice(rows, func(i, j int) bool {
		return rows[i].d > rows[j].d || rows[i].d == rows[j].d && rows[i].l.id < rows[j].l.id
	})
	for _, x := range rows {
		if x.d >= minPlus {
			u := []any{x.l.id, x.l.slot, round1(x.d)}
			if x.l.partner != 0 {
				u = append(u, x.l.partner)
			}
			out.U = append(out.U, u)
			if len(out.Top) < 3 && x.l.partner == 0 {
				out.Top = append(out.Top, topOut{core.GetItemByID(x.l.id).Name, g.boss[x.l.id], round1(x.d)})
			}
		}
		if os.Getenv("NX_FULL") != "" {
			out.Full = append(out.Full, []any{x.l.id, x.l.slot, round1(x.d), round1(x.se*10) / 10, len(x.l.vals), x.l.partner})
		}
	}
	single := map[int32]float64{}
	for id, x := range best {
		single[id] = x.d
	}
	out.S = r.sets(g, single)
	r.upto(nil, 2500, 0.95, 1)
	sum, sq := 0.0, 0.0
	for _, v := range r.base.vals {
		sum += v
		sq += v * v
	}
	k := float64(len(r.base.vals))
	out.D = round1(sum / k)
	out.E = round1(math.Sqrt(math.Max(0, sq/k-(sum/k)*(sum/k)) / k))
	out.Its = r.its
	return nil
}

// Wetz- und Gewichtsstein passend zur Waffe (wie auf der Seite)
func imbues(c *proto.ConsumesSpec, e gearSet) {
	if c == nil {
		return
	}
	fix := func(id int32, w core.ItemSpec) int32 {
		if id != core.DenseSharpeningStoneID && id != core.DenseWeightstoneID {
			return id
		}
		it := core.GetItemByID(w.ID)
		if it == nil {
			return 0
		}
		if slices.Contains(core.SharpWeaponTypes, it.WeaponType) {
			return core.DenseSharpeningStoneID
		}
		if slices.Contains(core.BluntWeaponTypes, it.WeaponType) {
			return core.DenseWeightstoneID
		}
		return 0
	}
	c.MhImbueId, c.OhImbueId = fix(c.MhImbueId, e[14]), fix(c.OhImbueId, e[15])
}

// Der Vorrat: alle Items, die in den Raids fallen und die diese Klasse tragen darf
func (g *gen) fill(probe []int32) {
	db := database.Load()
	npc := map[int32]string{}
	for _, x := range db.Npcs {
		npc[x.Id] = x.Name
	}
	seen := map[int32]bool{}
	for _, x := range db.Items {
		if seen[x.Id] || x.RequiredProfession != proto.Profession_ProfessionUnknown || len(x.ClassAllowlist) > 0 && !slices.Contains(x.ClassAllowlist, g.class) {
			continue
		}
		if len(probe) > 0 && !slices.Contains(probe, x.Id) {
			continue
		}
		if x.FactionRestriction == proto.UIItem_FACTION_RESTRICTION_ALLIANCE_ONLY && g.horde || x.FactionRestriction == proto.UIItem_FACTION_RESTRICTION_HORDE_ONLY && !g.horde {
			continue
		}
		for _, src := range x.Sources {
			d := src.GetDrop()
			if d == nil || !raids[d.ZoneId] {
				continue
			}
			it := core.GetItemByID(x.Id)
			if it == nil || !slices.ContainsFunc(core.EligibleSlotsForItem(it), func(s proto.ItemSlot) bool { return canEquip(*it, g.class, g.spec, int(s)) }) {
				break
			}
			seen[x.Id] = true
			g.pool = append(g.pool, *it)
			if g.boss[x.Id] = npc[d.NpcId]; g.boss[x.Id] == "" {
				g.boss[x.Id] = d.OtherName
			} else if n := kampf[g.boss[x.Id]]; n != "" {
				g.boss[x.Id] = n
			}
			break
		}
	}
	slices.SortFunc(g.pool, func(a, b core.Item) int { return int(a.ID - b.ID) })
}

// Einhandwaffe + zweite Hand gegen die getragene Zweihandwaffe: zuerst die besten beiden suchen, dann jedes Item mit dem besten Gegenstück
func (r *runner) pairs(g *gen, mh, oh []core.Item) []*lane {
	top := func(ls []*lane) *lane {
		r.upto(ls, 80, 0, 0.02)
		var b *lane
		var bd float64
		for _, l := range ls {
			if l.err != "" {
				continue
			}
			if d, _ := r.diff(l); b == nil || d > bd {
				b, bd = l, d
			}
		}
		return b
	}
	var ls []*lane
	for _, m := range mh {
		ls = append(ls, &lane{cand: cand{id: m.ID, slot: 14, gear: g.pair(m, core.Item{})}})
	}
	bm := top(ls)
	if bm == nil {
		return nil
	}
	m0 := *core.GetItemByID(bm.id)
	ls = nil
	for _, o := range oh {
		if !excludes(o, m0) && o.ID != m0.ID {
			ls = append(ls, &lane{cand: cand{id: o.ID, partner: m0.ID, slot: 15, gear: g.pair(m0, o)}})
		}
	}
	bo := top(ls)
	if bo == nil {
		return nil
	}
	o0 := *core.GetItemByID(bo.id)
	out := ls // jede zweite Hand mit der besten Waffe
	for _, m := range mh {
		if m.ID != m0.ID && m.ID != o0.ID && !excludes(m, o0) {
			out = append(out, &lane{cand: cand{id: m.ID, partner: o0.ID, slot: 14, gear: g.pair(m, o0)}})
		}
	}
	return append(out, &lane{cand: cand{id: m0.ID, partner: o0.ID, slot: 14, gear: g.pair(m0, o0)}})
}

// Sets: so viele Teile, dass der nächste Bonus zählt, jeweils mit den besten Teilen
func (r *runner) sets(g *gen, single map[int32]float64) []setOut {
	type job struct {
		o setOut
		l *lane
	}
	var jobs []job
	for _, set := range core.ItemSets() {
		holds := func(it core.Item) bool {
			return it.ID != 0 && (it.SetID > 0 && set.ID > 0 && it.SetID == set.ID || (it.SetID == 0 || set.ID == 0) && it.SetName != "" && it.SetName == set.Name)
		}
		have := 0
		var used [17]bool
		for i, w := range g.worn {
			if holds(w) {
				have++
				used[i] = true
			}
		}
		type piece struct {
			id   int32
			slot int
			d    float64
		}
		bySlot := map[int]piece{}
		for _, it := range g.pool {
			if !holds(it) || slices.ContainsFunc(g.base[:], func(s core.ItemSpec) bool { return s.ID == it.ID }) {
				continue
			}
			sl := core.EligibleSlotsForItem(&it)
			if len(sl) != 1 && it.Type != proto.ItemType_ItemTypeFinger {
				continue
			}
			slot := int(sl[0])
			if used[slot] || slot >= 14 {
				continue
			}
			if o, ok := bySlot[slot]; !ok || single[it.ID] > o.d {
				bySlot[slot] = piece{it.ID, slot, single[it.ID]}
			}
		}
		var ps []piece
		for _, x := range bySlot {
			ps = append(ps, x)
		}
		sort.Slice(ps, func(i, j int) bool { return ps[i].d > ps[j].d || ps[i].d == ps[j].d && ps[i].id < ps[j].id })
		var need []int
		for n := range set.Bonuses {
			need = append(need, int(n))
		}
		slices.Sort(need)
		for _, n := range need {
			k := n - have
			if k < 2 || k > len(ps) { // (ein Teil allein steht schon in der Liste)
				continue
			}
			gear := g.base
			o := setOut{Name: set.Name, Count: n}
			for _, x := range ps[:k] {
				gear[x.slot] = g.put(x.slot, *core.GetItemByID(x.id))
				o.Items = append(o.Items, x.id)
			}
			jobs = append(jobs, job{o, &lane{cand: cand{id: -int32(len(jobs) + 1), slot: 100 + len(jobs), gear: gear}, want: 0.6}})
		}
	}
	var out []setOut
	if len(jobs) == 0 {
		return out
	}
	old := r.lanes
	r.lanes = nil
	for _, j := range jobs {
		r.lanes = append(r.lanes, j.l)
	}
	r.solve(0.86, 0.95)
	r.lanes = old
	for _, j := range jobs {
		if j.l.err != "" {
			continue
		}
		d, _ := r.diff(j.l)
		if d < minPlus || slices.ContainsFunc(out, func(o setOut) bool { return o.Name == j.o.Name && o.Plus >= round1(d) }) {
			continue // (mehr Teile bringen nicht mehr als weniger)
		}
		j.o.Plus = round1(d)
		out = append(out, j.o)
	}
	return out
}

// Adresse der WoWSims-Seite mit genau diesen Einstellungen (Hash = zlib + base64, wie im Projekt beschrieben)
func link(s *proto.IndividualSimSettings, page string) (string, error) {
	raw, err := googleProto.Marshal(s)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	z, _ := zlib.NewWriterLevel(&b, zlib.BestCompression)
	z.Write(raw)
	z.Close()
	return page + "/#" + base64.StdEncoding.EncodeToString(b.Bytes()), nil
}
