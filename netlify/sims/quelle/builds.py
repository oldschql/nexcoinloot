"""Voreinstellungen (Export der WoWSims-Seite) -> builds.json für den Rechner. Aufruf: builds.py <Export-Ordner> <Ziel builds.json> <Ziel bis.json>"""
import json, sys, re, glob
E, Z, B = sys.argv[1:4]
IDX = {x['name']: x for x in json.load(open(E + '/index.json'))}
# Kürzel: (Export, Klasse, Seite, deutscher Name, englischer Name)
L = [
    ('fury', 'warrior_4', 'WARRIOR', 'warrior/dps', 'Furor, zwei Waffen', 'Fury, dual wield'),
    ('fury2h', 'warrior_5', 'WARRIOR', 'warrior/dps', 'Furor, Zweihand', 'Fury, two-hander'),
    ('arms', 'warrior_6', 'WARRIOR', 'warrior/dps', 'Waffen', 'Arms'),
    ('ret', 'ret_1', 'PALADIN', 'paladin/retribution', 'Vergeltung', 'Retribution'),
    ('reths', 'ret_2', 'PALADIN', 'paladin/retribution', 'Vergeltung, Heiliger Schock', 'Retribution, Holy Shock'),
    ('bm', 'hunter_3', 'HUNTER', 'hunter/dps', 'Tierherrschaft', 'Beast Mastery'),
    ('mm', 'hunter_2', 'HUNTER', 'hunter/dps', 'Treffsicherheit', 'Marksmanship'),
    ('sv', 'hunter_4', 'HUNTER', 'hunter/dps', 'Überleben, Fernkampf', 'Survival, ranged'),
    ('svw', 'hunter_1', 'HUNTER', 'hunter/dps', 'Überleben, Nah- und Fernkampf', 'Survival, melee weaving'),
    ('svm', 'hunter_5', 'HUNTER', 'hunter/dps', 'Überleben, Nahkampf', 'Survival, melee'),
    ('sub', 'rogue_10', 'ROGUE', 'rogue/dps', 'Täuschung', 'Subtlety'),
    ('hemo', 'rogue_12', 'ROGUE', 'rogue/dps', 'Meucheln und Täuschung', 'Hemorrhage, Seal Fate'),
    ('muti', 'rogue_2', 'ROGUE', 'rogue/dps', 'Meucheln', 'Assassination'),
    ('css', 'rogue_6', 'ROGUE', 'rogue/dps', 'Kampf', 'Combat'),
    ('cbs', 'rogue_8', 'ROGUE', 'rogue/dps', 'Kampf, Dolche', 'Combat, daggers'),
    ('cven', 'rogue_4', 'ROGUE', 'rogue/dps', 'Kampf, Gifte', 'Combat, poisons'),
    ('shadow', 'priest_1', 'PRIEST', 'priest/dps', 'Schatten', 'Shadow'),
    ('enh', 'enh_1', 'SHAMAN', 'shaman/enhancement', 'Verstärkung', 'Enhancement'),
    ('ele', 'ele_1', 'SHAMAN', 'shaman/elemental', 'Elementar', 'Elemental'),
    ('arcane', 'mage_2', 'MAGE', 'mage/dps', 'Arkan mit Feuer', 'Arcane with Fire'),
    ('arc2', 'mage_1', 'MAGE', 'mage/dps', 'Arkan', 'Arcane'),
    ('fire', 'mage_4', 'MAGE', 'mage/dps', 'Feuer', 'Fire'),
    ('ffb', 'mage_3', 'MAGE', 'mage/dps', 'Frostfeuer', 'Frostfire'),
    ('frost', 'mage_6', 'MAGE', 'mage/dps', 'Frost', 'Frost'),
    ('frost2', 'mage_5', 'MAGE', 'mage/dps', 'Frost, Verbrennen', 'Frost, Incinerate'),
    ('aff', 'warlock_4', 'WARLOCK', 'warlock/dps', 'Gebrechen', 'Affliction'),
    ('demof', 'warlock_1', 'WARLOCK', 'warlock/dps', 'Dämonologie, Feuer', 'Demonology, fire'),
    ('demos', 'warlock_2', 'WARLOCK', 'warlock/dps', 'Dämonologie, Schatten', 'Demonology, shadow'),
    ('destro', 'warlock_3', 'WARLOCK', 'warlock/dps', 'Zerstörung', 'Destruction'),
    ('cat', 'cat_0', 'DRUID', 'druid/feralcat', 'Katze', 'Feral cat'),
    ('bal', 'balance_1', 'DRUID', 'druid/balance', 'Gleichgewicht', 'Balance'),
]
HORDE = {'WARRIOR': 'RaceOrc', 'PALADIN': 'RaceUndead', 'HUNTER': 'RaceOrc', 'ROGUE': 'RaceOrc', 'PRIEST': 'RaceUndead', 'SHAMAN': 'RaceOrc', 'MAGE': 'RaceTroll', 'WARLOCK': 'RaceOrc', 'DRUID': 'RaceTauren'}
def punkte(t): a = (t.split('-') + ['', ''])[:3]; return [sum(map(int, x)) for x in a]
out, bis = [], {}
enc = json.load(open(E + '/ret_1.json'))['encounter']
for key, name, cls, seite, de, en in L:
    s = json.load(open('%s/%s.json' % (E, name))); p = s['player']
    bis[key] = [[i.get('id', 0), i.get('enchant', 0), i.get('randomSuffix', 0)] for i in p.pop('equipment')['items']]
    for k in ('itemSwap', 'bonusStats', 'name', 'enableItemSwap'): p.pop(k, None)
    p['race'] = HORDE[cls]
    keep = {k: s[k] for k in ('apiVersion', 'raidBuffs', 'debuffs', 'partyBuffs', 'player', 'tanks', 'targetDummies') if k in s}; keep['encounter'] = enc
    d = punkte(p['talentsString']); assert sum(d) == 51, (key, d)
    out.append({'k': key, 'c': cls, 'p': seite, 'de': de, 'en': en, 't': p['talentsString'], 'd': d, 's': keep})
    print(key.ljust(7), cls.ljust(8), '/'.join(map(str, d)).ljust(9), IDX[name]['build'].ljust(32), sum(1 for i in bis[key] if i[0]), 'Items', len(json.dumps(keep, separators=(',', ':'))), 'Zeichen')
json.dump(out, open(Z, 'w', encoding='utf-8'), ensure_ascii=False, separators=(',', ':')); json.dump(bis, open(B, 'w'), separators=(',', ':')); print('ok', len(open(Z, encoding='utf-8').read()))
