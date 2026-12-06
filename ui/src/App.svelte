<script lang="ts">
    // The page: what is open and how the channels do (Status), the channels, the rules, the
    // history of deliveries, the settings.
    import {onMount} from 'svelte';
    import {Header, Notices, ThemeSwitch} from 'occulite-ui';
    import {i18n, t} from 'occulite-ui/i18n';
    import {NoticesStore} from 'occulite-ui/notices';
    import {cycleTheme, theme} from 'occulite-ui/theme';

    import ChannelsTab from './ChannelsTab.svelte';
    import HistoryTab from './HistoryTab.svelte';
    import RulesTab from './RulesTab.svelte';
    import SettingsTab from './SettingsTab.svelte';
    import StatusTab from './StatusTab.svelte';
    import {get} from './api.js';
    import {RULE_HANDOVER, ruleFromLink, type Config, type Rule, type Status} from './model.js';

    const notices = new NoticesStore();
    let tab = $state('status');
    let config = $state<Config | undefined>();
    let status = $state<Status | undefined>();
    let loadError = $state('');
    // a rule another page made ready: from the link's hash (#rule-new?…), or handed over in the
    // session storage by a page inside the system's shell, which cannot give this frame a hash
    let prefill = $state<Rule | undefined>();

    function takeLink() {
        let r = ruleFromLink(location.hash);
        if (r) history.replaceState(null, '', location.pathname + location.search);
        try {
            const handed = sessionStorage.getItem(RULE_HANDOVER);
            if (handed !== null) {
                sessionStorage.removeItem(RULE_HANDOVER);
                r ??= ruleFromLink(handed);
            }
        } catch {
            /* no session storage: the link's hash is the way */
        }
        if (!r) return;
        prefill = r;
        tab = 'rules';
    }

    async function loadConfig() {
        try {
            config = await get<Config>('api/v1/config');
            loadError = '';
        } catch (e) {
            loadError = (e as Error).message;
        }
    }

    async function loadStatus() {
        try {
            status = await get<Status>('api/v1/status');
        } catch {
            /* the next poll tries again; the configuration's error is the one shown */
        }
    }

    onMount(() => {
        void loadConfig();
        void loadStatus();
        takeLink();
        window.addEventListener('hashchange', takeLink);
        const poll = setInterval(() => void loadStatus(), 3000);
        return () => {
            clearInterval(poll);
            window.removeEventListener('hashchange', takeLink);
        };
    });

    function changed(c: Config) {
        config = c;
        void loadStatus();
    }

    const failing = $derived(config ? config.channels.filter((c) => c.enabled && status?.channels[c.id]?.failing).length : 0);
    const tabs = $derived([
        {id: 'status', label: t('Status'), ...(failing ? {badge: '!'} : {})},
        {id: 'channels', label: t('Channels'), ...(config && config.channels.length === 0 ? {badge: '!'} : {})},
        {id: 'rules', label: t('Rules')},
        {id: 'history', label: t('History')},
        {id: 'settings', label: t('Settings')},
    ]);
</script>

<div class="nfy-app" lang={i18n.language}>
    <!-- the bar is the kit's Header, as Logic's and homematic-manager's: one flat line of the kit's header height
         (two below 1024 px), the tabs as tall as the bar, the page's own items at the right -->
    <Header title={t('Notifications')} items={tabs} bind:active={tab} navLabel={t('Notifications')} testId="header">
        {#snippet actions()}
            {#if config}<span class="hmm-header-text" title={t('Version {v}', {v: config.version})} data-testid="version">{t('Version {v}', {v: config.version})}</span>{/if}
            {#if !theme.followsShell}
                <ThemeSwitch theme={theme.choice} onclick={cycleTheme} />
            {/if}
        {/snippet}
    </Header>
    {#if loadError}
        <div class="nfy-banner" role="alert">{t('The page could not read the configuration: {error}', {error: loadError})}</div>
    {/if}
    <main class="nfy-page">
        {#if config}
            {#if tab === 'status'}
                <StatusTab {config} {status} onopen={(id) => (tab = id)} />
            {:else if tab === 'channels'}
                <ChannelsTab {config} {status} {notices} onchanged={changed} />
            {:else if tab === 'rules'}
                <RulesTab {config} {notices} onchanged={changed} {prefill} onprefilled={() => (prefill = undefined)} />
            {:else if tab === 'history'}
                <HistoryTab {notices} />
            {:else}
                <SettingsTab {config} {notices} onchanged={changed} />
            {/if}
        {:else if !loadError}
            <p class="nfy-muted">{t('Loading…')}</p>
        {/if}
    </main>
    <Notices notices={notices.visible} ondismiss={(id) => notices.dismiss(id)} />
</div>
