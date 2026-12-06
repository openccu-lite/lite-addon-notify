import {describe, expect, it} from 'vitest';

import {channelBody, channelComplete, channelTarget, defaultPort, emptyChannel, emptyRule, FIELDS, headerRows, headersOf, ruleChannels, ruleFilter, ruleFromLink, sameCondition, seconds, SOURCES, valueName, type Channel, type ChannelType} from './model.js';

const t = (key: string, params?: Record<string, string | number>) => key.replace(/\{(\w+)\}/g, (_, n: string) => String(params?.[n] ?? ''));

describe('channels', () => {
    it('knows when a form is complete', () => {
        const ch = emptyChannel('pushover');
        ch.name = 'Push';
        expect(channelComplete(ch)).toBe(false);
        ch.token = 't';
        ch.user_key = 'u';
        expect(channelComplete(ch)).toBe(true);
        // a saved channel's secrets count although the API never answers them
        const saved: Channel = {...emptyChannel('pushover'), id: 'push', name: 'Push', secrets: {token: true, user_key: true}};
        expect(channelComplete(saved)).toBe(true);
        expect(channelComplete({...saved, clear: ['token']})).toBe(false);
        expect(channelComplete({...saved, name: ' '})).toBe(false);
        // a required field that is no secret must be in the form
        expect(channelComplete({...emptyChannel('telegram'), name: 'T', secrets: {token: true}})).toBe(false);
    });
    it('has a form for every type, with the secrets marked', () => {
        for (const [type, fields] of Object.entries(FIELDS)) {
            expect(fields.length, type).toBeGreaterThan(0);
            for (const f of fields) if (f.name === 'token' || f.name === 'password' || f.name === 'user_key') expect(f.kind, `${type}.${f.name}`).toBe('secret');
        }
        for (const type of ['discord', 'slack', 'matrix'] as ChannelType[]) expect(FIELDS[type][0]!.kind).toBe('secret');
    });
    it('names the default port and the target without a secret', () => {
        expect(defaultPort({...emptyChannel('email'), security: 'tls'})).toBe(465);
        expect(defaultPort(emptyChannel('email'))).toBe(587);
        expect(defaultPort(emptyChannel('mqtt'))).toBe(1883);
        expect(channelTarget({...emptyChannel('ntfy'), target: 'ccu'})).toBe('https://ntfy.sh/ccu');
        expect(channelTarget({...emptyChannel('mqtt'), target: 'notify/x'})).toBe('127.0.0.1:1883 · notify/x');
        expect(channelTarget({...emptyChannel('discord'), url: 'https://secret'})).toBe('');
    });
    it('builds the body a save sends', () => {
        const b = channelBody({...emptyChannel('mqtt'), name: 'M', port: '' as unknown as number, qos: '1' as unknown as number, secrets: {password: true}, clear: []});
        expect(b.port).toBeUndefined();
        expect(b.qos).toBe(1);
        expect(b.secrets).toBeUndefined();
        expect(b.clear).toBeUndefined();
        expect(headersOf([...headerRows({A: '1'}), {name: ' ', value: 'x'}, {name: ' B ', value: '2'}])).toEqual({A: '1', B: '2'});
    });
});

describe('rules', () => {
    it('starts every source with what the server accepts', () => {
        for (const s of SOURCES) {
            const r = emptyRule(s);
            expect(r.source).toBe(s);
            expect(r.channels).toEqual([]);
        }
        expect(emptyRule('warning').batch_s).toBe(60);
        expect(emptyRule('digest').time).toBe('08:00');
        expect(emptyRule('datapoint').datapoint?.op).toBe('true');
    });
    it('summarises the filter and the channels', () => {
        expect(ruleFilter({...emptyRule('warning'), exclude_ids: ['storage']}, t)).toBe('severity.error, severity.warning · without storage');
        expect(ruleFilter(emptyRule('service'), t)).toBe('kind.unreach, kind.fault, kind.lowbat, kind.other · after 2 min');
        expect(ruleFilter({...emptyRule('datapoint'), datapoint: {interface: 'HmIP-RF', address: 'A:1', key: 'STATE', op: 'gt', value: '21', for_s: 600}}, t)).toBe('A:1 STATE op.gt 21 · for 10 min');
        expect(ruleFilter({...emptyRule('datapoint'), datapoint: {interface: 'HmIP-RF', address: 'A:1', key: 'STATE', op: 'true'}}, t)).toBe('A:1 STATE op.true');
        expect(ruleFilter(emptyRule('inbound'), t)).toBe('every sender');
        expect(ruleFilter({...emptyRule('digest'), only_open: true}, t)).toBe('daily at 08:00 · only when something is open');
        const channels = [{...emptyChannel('ntfy'), id: 'a', name: 'Phone'}];
        expect(ruleChannels(emptyRule('system'), channels, t)).toBe('every channel');
        expect(ruleChannels({...emptyRule('system'), channels: ['a', 'gone']}, channels, t)).toBe('Phone, gone');
        expect([seconds(90), seconds(600), seconds(7200)]).toEqual(['90 s', '10 min', '2 h']);
    });
});

describe('a rule prefilled from a link', () => {
    it('reads the datapoint, the condition and how it is delivered', () => {
        const q = new URLSearchParams({interface: 'Alarm', address: 'area-haus:1', key: 'ALARM', op: 'true', label: '{ALARM_KIND|INTRUSION=Einbruch}: {ALARM_SENSOR}', link: '/addons/alarm/', name: 'Alarm im Haus', priority: 'high', resolved: '1'});
        const r = ruleFromLink('#rule-new?' + q.toString())!;
        expect(r).toMatchObject({id: '', name: 'Alarm im Haus', source: 'datapoint', enabled: true, channels: [], priority: 'high', resolved: true, batch_s: 0, ignore_quiet: false, every_time: false});
        expect(r.datapoint).toEqual({interface: 'Alarm', address: 'area-haus:1', key: 'ALARM', op: 'true', value: '', for_s: 0, label: '{ALARM_KIND|INTRUSION=Einbruch}: {ALARM_SENSOR}', link: '/addons/alarm/'});
        // the bare query, as a page inside the shell hands it over
        expect(ruleFromLink('?' + q.toString())).toEqual(r);
    });
    it('takes an empty comparison value, a time and the other switches', () => {
        const r = ruleFromLink('#rule-new?interface=Alarm&address=area-haus:1&key=ALARM_SENSOR&op=ne&value=&for_s=600&batch_s=30&resolved=0&ignore_quiet=true&every_time=1')!;
        expect(r.datapoint).toMatchObject({op: 'ne', value: '', for_s: 600});
        expect(r).toMatchObject({name: '', priority: 'normal', resolved: false, batch_s: 30, ignore_quiet: true, every_time: true});
        expect(ruleFromLink('#rule-new?interface=i&address=a&key=STATE&op=eq&value=ARMED_FULL')!.datapoint!.value).toBe('ARMED_FULL');
    });
    it('drops what a rule cannot have', () => {
        const r = ruleFromLink('#rule-new?interface=i&address=a&key=k&op=like&value=3&priority=urgent&for_s=-5&batch_s=99999&link=https://elsewhere.example/&name=' + 'x'.repeat(100))!;
        expect(r.datapoint).toMatchObject({op: 'true', value: '', for_s: 0, link: ''});
        expect(r).toMatchObject({priority: 'normal', batch_s: 3600});
        expect(r.name).toHaveLength(64);
        for (const link of ['//elsewhere.example/', '/a b', 'addons/alarm/', '/a\\b']) expect(ruleFromLink('#rule-new?interface=i&address=a&key=k&link=' + encodeURIComponent(link))!.datapoint!.link, link).toBe('');
        expect(ruleFromLink('#rule-new?interface=i&address=a&key=k&op=true&value=3')!.datapoint!.value).toBe('');
    });
    it('is not every hash', () => {
        for (const h of ['', '#', '#rules', '#rule-new', '#rule-new?interface=i&address=a', '#rule-new?interface=i&key=k', '#rule-new?address=a&key=k', '#other?interface=i&address=a&key=k', 'interface=i&address=a&key=k']) expect(ruleFromLink(h), h).toBeUndefined();
    });
    it('knows a rule with the same condition, and a list entry by its name', () => {
        const a = ruleFromLink('#rule-new?interface=i&address=a&key=k&op=eq&value=3')!;
        expect(sameCondition(a, structuredClone(a))).toBe(true);
        expect(sameCondition(a, {...a, datapoint: {...a.datapoint!, value: '4'}})).toBe(false);
        expect(sameCondition(a, {...a, datapoint: {...a.datapoint!, for_s: 60}})).toBe(false);
        expect(sameCondition(a, emptyRule('warning'))).toBe(false);
        expect(sameCondition(a, {...a, datapoint: undefined})).toBe(false);
        const d = a.datapoint!;
        expect(sameCondition({...a, datapoint: {interface: d.interface, address: d.address, key: d.key, op: d.op, value: '3'}}, a)).toBe(true);
        expect(valueName({key: 'STATE', type: 'ENUM', list: ['DISARMED', 'ARMING']}, 1)).toBe('ARMING (1)');
        expect(valueName({key: 'STATE', type: 'ENUM', list: ['DISARMED']}, 4)).toBe('4');
        expect(valueName({key: 'ALARM', type: 'BOOL'}, false)).toBe('false');
        expect(valueName(undefined, undefined)).toBe('');
        expect(ruleFilter({...a, datapoint: {...d, op: 'ne', value: ''}}, t)).toBe('a k op.ne nothing (empty)');
    });
});
