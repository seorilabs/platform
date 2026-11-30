import assert from 'node:assert/strict';
import {readFileSync} from 'node:fs';
import test from 'node:test';
import {mergeLizardIapCatalog} from './merge-lizard-iap-catalog.mjs';
const read = p => JSON.parse(readFileSync(new URL(p, import.meta.url), 'utf8'));
const candidate = read('../registry/iap-catalog/lizard-tycoon.json');
const species = ['sp_panther_chameleon', 'sp_ackie_monitor', 'sp_african_fat_tailed_gecko'];
const previousSpecies = ['sp_bearded_dragon', 'sp_blue_tongue_skink', 'sp_veiled_chameleon'];
const old = Object.fromEntries(Object.entries(candidate.apps['lizard-tycoon'].entitlements).filter(([id]) => !species.includes(id)));
const current = {version: 2, apps: {'other-game': {entitlements: {old_item: {type: 'non_consumable', google_play: 'old_item'}}}, 'lizard-tycoon': {entitlements: old}}};

test('AC-3: adds three native species from 18 to 21 and preserves every existing item and other app', () => {
  assert.equal(Object.keys(old).length,18);
  const before = structuredClone(current);
  const result = mergeLizardIapCatalog(current,candidate);
  assert.equal(Object.keys(result.apps['lizard-tycoon'].entitlements).length,21);
  for (const [id,entry] of Object.entries(old)) assert.deepEqual(result.apps['lizard-tycoon'].entitlements[id],entry);
  assert.deepEqual(result.apps['other-game'], current.apps['other-game']);
  assert.deepEqual(current,before);
  assert.deepEqual(mergeLizardIapCatalog(result,candidate),result);
  for (const id of species) assert.deepEqual(Object.keys(result.apps['lizard-tycoon'].entitlements[id]).sort(),['app_store','google_play']);
  const app=read('../registry/apps/lizard-tycoon.json');
  assert.deepEqual([...app.iap.entitlement_ids].sort(),Object.keys(candidate.apps['lizard-tycoon'].entitlements).sort());
});

test('AC-3: rejects product drift, missing base items, partial install and unexpected additions', () => {
  assert.throws(() => mergeLizardIapCatalog({version:1,entitlements:old},candidate));
  for(const mutate of [
    e=>{e.sp_galaxy_gecko.google_play='unexpected';},
    e=>{delete e.crystal_300;},
    e=>{delete e.sp_bearded_dragon.app_store;},
    e=>{e.sp_ackie_monitor={google_play:'sp_ackie_monitor'};},
    e=>{e.unknown={google_play:'unknown'};}
  ]) {
    const drift=structuredClone(current);mutate(drift.apps['lizard-tycoon'].entitlements);
    assert.throws(()=>mergeLizardIapCatalog(drift,candidate));
  }
});

test('AC-3: supports an earlier complete catalog and rejects partial or out-of-order batches', () => {
  const earlier = structuredClone(current);
  const entries = earlier.apps['lizard-tycoon'].entitlements;
  for (const id of previousSpecies) delete entries[id];
  assert.equal(Object.keys(entries).length, 15);
  assert.deepEqual(mergeLizardIapCatalog(earlier, candidate), mergeLizardIapCatalog(current, candidate));

  const invalidCandidate = structuredClone(candidate);
  delete invalidCandidate.apps['lizard-tycoon'].entitlements[previousSpecies[0]].app_store;
  assert.throws(() => mergeLizardIapCatalog(earlier, invalidCandidate), /candidate Apple SKU missing or invalid/);

  const approved = candidate.apps['lizard-tycoon'].entitlements;
  for (const id of species) entries[id] = approved[id];
  assert.throws(() => mergeLizardIapCatalog(earlier, candidate), /out of order/);
  for (const id of species) delete entries[id];
  entries[previousSpecies[0]] = approved[previousSpecies[0]];
  assert.throws(() => mergeLizardIapCatalog(earlier, candidate), /partially installed/);
});
