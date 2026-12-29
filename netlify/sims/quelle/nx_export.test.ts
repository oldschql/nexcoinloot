// Schreibt die Voreinstellungen aller Schadens-Specs so heraus, wie die Seite sie beim Rechnen benutzt.
import { applyBuild } from '@features/settings/model/apply_build';
import { applyIndividualDefaults } from '@features/settings/model/apply_defaults';
import { APLRotation, APLRotation_Type } from '@generated/proto/apl';
import { Encounter } from '@generated/proto/common';
import { IndividualSimSettings } from '@generated/proto/ui';
import { makeIndividualSim, serveRealDatabase } from '@testing/sim/individual_sim';
import { mkdirSync, writeFileSync } from 'node:fs';
import { beforeAll, expect, it, vi } from 'vitest';

import balance from './specs/druid/balance/spec';
import cat from './specs/druid/feralcat/spec';
import hunter from './specs/hunter/dps/spec';
import mage from './specs/mage/dps/spec';
import ret from './specs/paladin/retribution/spec';
import priest from './specs/priest/dps/spec';
import rogue from './specs/rogue/dps/spec';
import ele from './specs/shaman/elemental/spec';
import enh from './specs/shaman/enhancement/spec';
import warlock from './specs/warlock/dps/spec';
import warrior from './specs/warrior/dps/spec';

vi.mock('@sim/workers/worker_pool', async () => (await import('@testing/sim/worker_pool')).idleWorkerPool());
beforeAll(serveRealDatabase);

const OUT = process.env.NX_OUT!;
const DEFS: Record<string, any> = { balance, cat, hunter, mage, ret, priest, rogue, ele, enh, warlock, warrior };

it('schreibt alles heraus', async () => {
	mkdirSync(OUT, { recursive: true });
	const index: any[] = [];
	for (const [key, def] of Object.entries(DEFS)) {
		const builds = [undefined, ...(def.presets.builds ?? [])];
		for (const [n, b] of builds.entries()) {
			const { host, player, sim } = await makeIndividualSim({ spec: def.spec, config: def });
			applyIndividualDefaults(Object.assign(host, { statWeightActionSettings: { applyDefaults() {} }, statSweepSettings: { applyDefaults() {} } }) as any);
			if (b) applyBuild(b, host);
			for (const d of def.derivedSettings ?? []) d.apply(player as any);
			const s = host.toProto();
			s.player = player.toProto(true, true);
			s.player.rotation = APLRotation.clone(s.player.rotation!);
			s.player.rotation.type = APLRotation_Type.TypeAPL;
			const name = `${key}_${n}`;
			writeFileSync(`${OUT}/${name}.json`, IndividualSimSettings.toJsonString(s));
			index.push({ name, spec: def.spec, build: b ? `${b.group ? b.group + ' / ' : ''}${b.name}` : 'Voreinstellung', talents: s.player.talentsString, race: s.player.race, swap: s.player.enableItemSwap, enc: s.encounter ? Encounter.toJsonString(s.encounter).slice(0, 90) : '', gear: s.player.equipment?.items.filter(i => i.id).length });
		}
	}
	writeFileSync(`${OUT}/index.json`, JSON.stringify(index, null, 1));
	expect(index.length).toBeGreaterThan(10);
}, 120000);
