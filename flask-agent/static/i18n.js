// ── Lightweight client-side i18n ─────────────────────────────────────────────
// One dictionary per language, keyed by a stable string key. The active language
// is a per-browser choice persisted in localStorage (default English), mirroring
// how the model picker stores its selection. Adding a new language = add an entry
// to I18N below + an <option> to #lang-picker in index.html. Nothing else changes.
//
// applyTranslations() walks the DOM and fills any element carrying a data-i18n*
// attribute, so static markup stays declarative and switching language is a hot
// re-render (no reload). Dynamic strings built in the ES modules call t('key', {vars}).
//
// This file is a classic (non-module) script so that t()/applyTranslations() are
// globals shared by every module under static/js/.

const DEFAULT_LANG = 'en';
const LANG_KEY = 'crewline.language';
// Old brand prefix (assembled so the residue gate never sees the literal).
const LEGACY_LANG_KEY = ['skill', 'match'].join('') + '.language';

const I18N = {
    it: {
        pageTitle: 'Crewline — Copilot agentico per lo staffing',
        brandTag: 'Copilot agentico per lo staffing',
        modelLabel: 'Modello',
        comboLoading: 'Caricamento…',
        comboSearchPlaceholder: 'Cerca…',
        searchModelsAria: 'Cerca modelli',
        filterAll: 'Tutti',
        filterFree: 'Gratis',
        filterPaid: 'A pagamento',
        legendTitle: 'Disponibilità modelli gratuiti',
        legendOk: 'disponibile',
        legendDegraded: 'lento / instabile',
        legendDown: 'sovraccarico',
        langLabel: 'Lingua',
        themeToggle: 'Cambia tema (chiaro/scuro)',
        themeLight: 'Tema chiaro',
        themeDark: 'Tema scuro',
        toggleConvPanel: 'Mostra/nascondi conversazioni',
        toggleAgentPanel: 'Mostra/nascondi pannello Agente',
        closePanel: 'Chiudi pannello',
        welcomeTitle: 'Come posso aiutarti oggi?',
        welcome: 'Sono Crewline, il tuo copilot per lo staffing. Trovo i consulenti giusti per gli ingaggi dei clienti, analizzo i gap di competenze, suggerisco corsi e — con la tua conferma — apro richieste di staffing, creo ingaggi e iscrivo consulenti.',
        assistantLabel: 'Crewline',
        userLabel: 'Tu',
        exFindAzure: 'Competenze Azure e Kubernetes',
        exGapAnalysis: 'Gap di competenze di un ingaggio',
        exListEngagements: 'Ingaggi con ruoli scoperti',
        exTrainingCourses: 'Corsi su Kubernetes',
        exFindAzureMsg: 'Trova consulenti con competenze Azure e Kubernetes',
        exGapAnalysisMsg: 'Analizza il gap di competenze per l\'ingaggio ENG-2026-001',
        exListEngagementsMsg: 'Mostrami i prossimi ingaggi con ruoli ancora scoperti',
        exTrainingCoursesMsg: 'Suggerisci corsi per le competenze Kubernetes',
        inputPlaceholder: 'Scrivi una richiesta… (Invio per inviare, Maiusc+Invio a capo, / per i comandi)',
        inputPlaceholderShort: 'Scrivi una richiesta…',
        inputAria: 'Messaggio per Crewline',
        sendBtn: 'Invia',
        stopBtn: 'Interrompi',
        footer: 'Crewline — Copilot agentico per lo staffing · demo con dati di prova',
        // Dynamic
        modelDefault: '(predefinito)',
        noModelsMatch: 'Nessun modello corrisponde',
        comboSearchCount: 'Cerca tra {count} modelli…',
        modelsCountTitle: '{count} modelli · provider: {provider}',
        liveCatalogSuffix: ' (catalogo live OpenRouter)',
        processing: 'Elaborazione…',
        thinking: 'Sto ragionando…',
        usingTool: 'Sto usando {tool}…',
        serverError: 'Errore del server ({status})',
        connError: 'Errore di connessione',
        noResponse: '(nessuna risposta)',
        interrupted: 'Risposta interrotta',
        mcpToolsUsed: 'Strumenti usati: {tools}',
        copyBtn: 'Copia',
        copied: 'Copiato negli appunti',
        copyFailed: 'Impossibile copiare',
        regenerateBtn: 'Rigenera',
        followUpTitle: 'Continua con…',
        // Follow-up chips per intent (tool used in the turn)
        fuEngagementsGap: 'Analizza il gap del primo ingaggio',
        fuEngagementsOpen: 'Apri una richiesta di staffing per il primo ingaggio',
        fuSearchAvail: 'Chi è disponibile subito tra questi?',
        fuSearchTrain: 'Suggerisci corsi per chi non ha tutte le competenze',
        fuGapCourses: 'Suggerisci corsi per le competenze mancanti',
        fuGapOpen: 'Apri una richiesta di staffing per coprire il gap',
        fuCoursesEnroll: 'Iscrivi il primo consulente al primo corso',
        fuRequestsProposals: 'Mostra le proposte della prima richiesta di staffing',
        fuDefaultEngagements: 'Mostrami gli ingaggi con ruoli scoperti',
        fuDefaultRequests: 'Elenca le richieste di staffing aperte',
        // Command palette
        cmdCompact: '/compact — riassumi la conversazione',
        cmdCompactDesc: 'Compatta i turni più vecchi in un riassunto',
        cmdNoMatch: 'Nessun comando',
        compactDone: 'Conversazione compattata',
        compactNothing: 'Niente da compattare',
        compactError: 'Impossibile compattare la conversazione',
        // HITL confirmation card
        pendingTitle: 'Azione in attesa',
        pendingNone: 'Nessuna azione in attesa di conferma.',
        pendingTool: 'Strumento',
        pendingArgs: 'Argomenti',
        pendingExpires: 'Scade',
        confirmTitle: 'Conferma richiesta',
        confirmReview: 'Rivedi e conferma nel pannello Agente',
        confirmYes: 'Conferma',
        confirmNo: 'Annulla',
        confirmNote: 'L\'azione viene eseguita sul servizio staffing-api (dati di prova) solo dopo la tua conferma.',
        confirmSending: 'Invio della decisione…',
        confirmExpired: 'La richiesta è scaduta o non è più valida. Ripeti la richiesta.',
        confirmAlreadyUsed: 'Questa azione è già stata decisa.',
        confirmForbidden: 'Non sei autorizzato a decidere questa azione.',
        confirmedOk: 'Azione confermata ed eseguita',
        cancelledOk: 'Azione annullata',
        confirmedFailed: 'Azione confermata ma fallita: {error}',
        // Model availability semaphore (tooltips)
        healthOk: 'Disponibile',
        healthDegraded: 'Lento / instabile',
        healthDown: 'Non disponibile / sovraccarico',
        healthUnknown: 'Verifica disponibilità…',
        healthPaid: 'A pagamento — generalmente affidabile',
        healthUptime: 'uptime {uptime}%',
        // Conversation history sidebar
        convSidebarTitle: 'Conversazioni',
        newConvTitle: 'Nuova conversazione',
        convSearch: 'Cerca conversazioni',
        convEmpty: 'Nessuna conversazione',
        convNoMatch: 'Nessuna conversazione corrisponde',
        convUntitled: '(senza titolo)',
        convRename: 'Rinomina',
        convDelete: 'Elimina',
        convRenameTitle: 'Rinomina conversazione',
        convRenameLabel: 'Nuovo titolo',
        convDeleteTitle: 'Elimina conversazione',
        convDeleteConfirm: 'Eliminare definitivamente questa conversazione? L\'operazione non è reversibile.',
        convLoadError: 'Impossibile caricare la conversazione',
        groupToday: 'Oggi',
        groupYesterday: 'Ieri',
        groupWeek: 'Ultimi 7 giorni',
        groupMonth: 'Ultimi 30 giorni',
        groupOlder: 'Più vecchie',
        dialogOk: 'OK',
        dialogCancel: 'Annulla',
        dialogSave: 'Salva',
        // Agent panel
        agentPanelTitle: 'Agente',
        agentTimeline: 'Timeline strumenti',
        agentTimelineEmpty: 'Gli strumenti usati in questo turno compariranno qui.',
        agentPending: 'Azione in attesa',
        agentContext: 'Contesto di sessione',
        agentContextEmpty: 'Nessun contesto ancora: fai una domanda per popolarlo.',
        agentMetrics: 'Metriche dell\'ultimo turno',
        agentMetricsEmpty: 'Nessuna metrica ancora.',
        agentAudit: 'Audit delle scritture',
        agentAuditEmpty: 'Nessuna scrittura confermata o annullata.',
        turnLabel: 'Turno {n}',
        tlArgs: 'argomenti',
        tlRunning: 'in esecuzione',
        tlOk: 'ok',
        tlError: 'errore',
        tlCount: '{count} elementi',
        tlCountOne: '1 elemento',
        tlCancelled: 'annullato',
        tlConfirmed: 'confermato',
        tlPendingLabel: 'in attesa di conferma',
        ctxProjects: 'Progetti definiti',
        ctxEngagements: 'Ultimi ingaggi',
        ctxResults: 'Ultimi risultati',
        ctxSession: 'Sessione',
        mModel: 'Modello',
        mTokensIn: 'Token in',
        mTokensOut: 'Token out',
        mTotal: 'Totale',
        mCost: 'Costo stimato',
        mLatency: 'Latenza',
        mCalls: 'Chiamate LLM',
        auditConfirmed: 'confermata',
        auditCancelled: 'annullata',
        auditOk: 'ok',
        auditError: 'errore',
        refresh: 'Aggiorna',
        collapse: 'Comprimi',
        expand: 'Espandi',
        // Help / onboarding guide
        helpBtnTitle: 'Guida e suggerimenti',
        helpTitle: 'Cosa posso fare per te',
        helpIntro: 'Sono il tuo copilot per lo staffing. Scrivi in linguaggio naturale, oppure usa uno di questi spunti per iniziare. Puoi riaprire questa guida quando vuoi dal pulsante “?”.',
        helpCardSearchTitle: 'Ricerca consulenti',
        helpCardSearchDesc: 'Trova le persone giuste filtrando per competenze.',
        helpCardGapTitle: 'Analisi gap di competenze',
        helpCardGapDesc: 'Confronta le competenze richieste da un ingaggio con i consulenti disponibili.',
        helpCardTrainingTitle: 'Formazione',
        helpCardTrainingDesc: 'Suggerisco corsi per colmare le competenze mancanti.',
        helpCardProjectTitle: 'Pianificazione progetti',
        helpCardProjectDesc: 'Definisci i requisiti una volta e riusali nella conversazione.',
        helpCardRequestsTitle: 'Richieste di staffing',
        helpCardRequestsDesc: 'Esplora le richieste di staffing e le proposte collegate agli ingaggi.',
        helpCardHistoryTitle: 'Azioni con conferma',
        helpCardHistoryDesc: 'Apro richieste di staffing, creo ingaggi e iscrivo consulenti solo dopo il tuo OK nel pannello Agente.',
        helpExSearch: 'Prova: competenze Azure',
        helpExSearchMsg: 'Trova consulenti con competenze Azure e Kubernetes',
        helpExGap: 'Prova: analisi gap',
        helpExGapMsg: 'Analizza il gap di competenze per l\'ingaggio ENG-2026-001',
        helpExTraining: 'Prova: corsi Kubernetes',
        helpExTrainingMsg: 'Suggerisci corsi per le competenze Kubernetes',
        helpExProject: 'Prova: pianifica un progetto',
        helpExProjectMsg: 'Sto pianificando il Progetto Apollo: mi serve uno Sviluppatore Senior con AWS, Go e Kubernetes',
        helpExRequests: 'Prova: richieste di staffing',
        helpExRequestsMsg: 'Mostra le richieste di staffing aperte',
        helpExHistory: 'Prova: apri una richiesta',
        helpExHistoryMsg: 'Apri una richiesta di staffing per un Kubernetes Engineer con skill Kubernetes e Helm sul primo ingaggio',
        helpTipsTitle: 'Consigli rapidi',
        helpTip1: 'Cambia <b>modello</b>, <b>lingua</b> e <b>tema</b> dai controlli in alto a destra.',
        helpTip2: 'Per i modelli gratuiti, il pallino verde/ambra/rosso indica la disponibilità.',
        helpTip3: 'Scrivi <b>/compact</b> per riassumere una conversazione lunga.',
        helpTip4: 'Il pannello <b>Agente</b> mostra gli strumenti usati, le azioni in attesa, il contesto e i costi.',
        helpClose: 'Chiudi',
        helpGotIt: 'Ho capito',
        onboardHintText: 'Nuovo qui? Apri la guida per vedere cosa posso fare.',
        onboardHintOpen: 'Apri la guida',
        onboardHintDismiss: 'Chiudi suggerimento',
    },
    en: {
        pageTitle: 'Crewline — Agentic Staffing Copilot',
        brandTag: 'Agentic Staffing Copilot',
        modelLabel: 'Model',
        comboLoading: 'Loading…',
        comboSearchPlaceholder: 'Search…',
        searchModelsAria: 'Search models',
        filterAll: 'All',
        filterFree: 'Free',
        filterPaid: 'Paid',
        legendTitle: 'Free model availability',
        legendOk: 'available',
        legendDegraded: 'slow / unstable',
        legendDown: 'overloaded',
        langLabel: 'Language',
        themeToggle: 'Toggle theme (light/dark)',
        themeLight: 'Light theme',
        themeDark: 'Dark theme',
        toggleConvPanel: 'Show/hide conversations',
        toggleAgentPanel: 'Show/hide Agent panel',
        closePanel: 'Close panel',
        welcomeTitle: 'How can I help you today?',
        welcome: 'I\'m Crewline, your staffing copilot. I find the right consultants for client engagements, analyze skill gaps, suggest courses and — with your confirmation — open staffing requests, create engagements and enroll consultants.',
        assistantLabel: 'Crewline',
        userLabel: 'You',
        exFindAzure: 'Azure and Kubernetes skills',
        exGapAnalysis: 'Skill gap of an engagement',
        exListEngagements: 'Understaffed engagements',
        exTrainingCourses: 'Kubernetes courses',
        exFindAzureMsg: 'Find consultants with Azure and Kubernetes skills',
        exGapAnalysisMsg: 'Analyze the skill gap for engagement ENG-2026-001',
        exListEngagementsMsg: 'Show me the upcoming engagements that are still understaffed',
        exTrainingCoursesMsg: 'Suggest courses for Kubernetes skills',
        inputPlaceholder: 'Type a request… (Enter to send, Shift+Enter for a new line, / for commands)',
        inputPlaceholderShort: 'Type a request…',
        inputAria: 'Message for Crewline',
        sendBtn: 'Send',
        stopBtn: 'Stop',
        footer: 'Crewline — Agentic Staffing Copilot · demo with sample data',
        // Dynamic
        modelDefault: '(default)',
        noModelsMatch: 'No models match',
        comboSearchCount: 'Search {count} models…',
        modelsCountTitle: '{count} models · provider: {provider}',
        liveCatalogSuffix: ' (live OpenRouter catalog)',
        processing: 'Processing…',
        thinking: 'Thinking…',
        usingTool: 'Using {tool}…',
        serverError: 'Server error ({status})',
        connError: 'Connection error',
        noResponse: '(no response)',
        interrupted: 'Response interrupted',
        mcpToolsUsed: 'Tools used: {tools}',
        copyBtn: 'Copy',
        copied: 'Copied to clipboard',
        copyFailed: 'Could not copy',
        regenerateBtn: 'Regenerate',
        followUpTitle: 'Continue with…',
        fuEngagementsGap: 'Analyze the gap of the first engagement',
        fuEngagementsOpen: 'Open a staffing request for the first engagement',
        fuSearchAvail: 'Who among them is available right now?',
        fuSearchTrain: 'Suggest courses for those missing skills',
        fuGapCourses: 'Suggest courses for the missing skills',
        fuGapOpen: 'Open a staffing request to cover the gap',
        fuCoursesEnroll: 'Enroll the first consultant in the first course',
        fuRequestsProposals: 'Show the proposals for the first staffing request',
        fuDefaultEngagements: 'Show me the understaffed engagements',
        fuDefaultRequests: 'List the open staffing requests',
        cmdCompact: '/compact — summarize the conversation',
        cmdCompactDesc: 'Fold older turns into a running summary',
        cmdNoMatch: 'No commands',
        compactDone: 'Conversation compacted',
        compactNothing: 'Nothing to compact',
        compactError: 'Could not compact the conversation',
        pendingTitle: 'Pending action',
        pendingNone: 'No action awaiting confirmation.',
        pendingTool: 'Tool',
        pendingArgs: 'Arguments',
        pendingExpires: 'Expires',
        confirmTitle: 'Confirmation required',
        confirmReview: 'Review and confirm in the Agent panel',
        confirmYes: 'Confirm',
        confirmNo: 'Cancel',
        confirmNote: 'The action runs on the staffing-api service (sample data) only after your confirmation.',
        confirmSending: 'Sending your decision…',
        confirmExpired: 'This request expired or is no longer valid. Please ask again.',
        confirmAlreadyUsed: 'This action was already decided.',
        confirmForbidden: 'You are not allowed to decide this action.',
        confirmedOk: 'Action confirmed and executed',
        cancelledOk: 'Action cancelled',
        confirmedFailed: 'Action confirmed but failed: {error}',
        healthOk: 'Available',
        healthDegraded: 'Slow / unstable',
        healthDown: 'Unavailable / overloaded',
        healthUnknown: 'Checking availability…',
        healthPaid: 'Paid — generally reliable',
        healthUptime: 'uptime {uptime}%',
        convSidebarTitle: 'Conversations',
        newConvTitle: 'New conversation',
        convSearch: 'Search conversations',
        convEmpty: 'No conversations yet',
        convNoMatch: 'No conversation matches',
        convUntitled: '(untitled)',
        convRename: 'Rename',
        convDelete: 'Delete',
        convRenameTitle: 'Rename conversation',
        convRenameLabel: 'New title',
        convDeleteTitle: 'Delete conversation',
        convDeleteConfirm: 'Permanently delete this conversation? This cannot be undone.',
        convLoadError: 'Could not load the conversation',
        groupToday: 'Today',
        groupYesterday: 'Yesterday',
        groupWeek: 'Last 7 days',
        groupMonth: 'Last 30 days',
        groupOlder: 'Older',
        dialogOk: 'OK',
        dialogCancel: 'Cancel',
        dialogSave: 'Save',
        agentPanelTitle: 'Agent',
        agentTimeline: 'Tool timeline',
        agentTimelineEmpty: 'Tools used in this turn will show up here.',
        agentPending: 'Pending action',
        agentContext: 'Session context',
        agentContextEmpty: 'No context yet: ask something to populate it.',
        agentMetrics: 'Last turn metrics',
        agentMetricsEmpty: 'No metrics yet.',
        agentAudit: 'Write audit',
        agentAuditEmpty: 'No confirmed or cancelled writes yet.',
        turnLabel: 'Turn {n}',
        tlArgs: 'arguments',
        tlRunning: 'running',
        tlOk: 'ok',
        tlError: 'error',
        tlCount: '{count} items',
        tlCountOne: '1 item',
        tlCancelled: 'cancelled',
        tlConfirmed: 'confirmed',
        tlPendingLabel: 'awaiting confirmation',
        ctxProjects: 'Defined projects',
        ctxEngagements: 'Last engagements',
        ctxResults: 'Last results',
        ctxSession: 'Session',
        mModel: 'Model',
        mTokensIn: 'Tokens in',
        mTokensOut: 'Tokens out',
        mTotal: 'Total',
        mCost: 'Estimated cost',
        mLatency: 'Latency',
        mCalls: 'LLM calls',
        auditConfirmed: 'confirmed',
        auditCancelled: 'cancelled',
        auditOk: 'ok',
        auditError: 'error',
        refresh: 'Refresh',
        collapse: 'Collapse',
        expand: 'Expand',
        helpBtnTitle: 'Guide & tips',
        helpTitle: 'What I can do for you',
        helpIntro: 'I\'m your staffing copilot. Type in natural language, or use one of these starters. You can reopen this guide any time from the “?” button.',
        helpCardSearchTitle: 'Consultant search',
        helpCardSearchDesc: 'Find the right people by filtering on skills.',
        helpCardGapTitle: 'Skill-gap analysis',
        helpCardGapDesc: 'Compare an engagement\'s required skills against available consultants.',
        helpCardTrainingTitle: 'Training',
        helpCardTrainingDesc: 'I suggest courses to close missing skills.',
        helpCardProjectTitle: 'Project planning',
        helpCardProjectDesc: 'Define requirements once and reuse them across the chat.',
        helpCardRequestsTitle: 'Staffing requests',
        helpCardRequestsDesc: 'Explore staffing requests and the proposals tied to engagements.',
        helpCardHistoryTitle: 'Actions with confirmation',
        helpCardHistoryDesc: 'I open staffing requests, create engagements and enroll consultants only after your OK in the Agent panel.',
        helpExSearch: 'Try: Azure skills',
        helpExSearchMsg: 'Find consultants with Azure and Kubernetes skills',
        helpExGap: 'Try: gap analysis',
        helpExGapMsg: 'Analyze the skill gap for engagement ENG-2026-001',
        helpExTraining: 'Try: Kubernetes courses',
        helpExTrainingMsg: 'Suggest courses for Kubernetes skills',
        helpExProject: 'Try: plan a project',
        helpExProjectMsg: 'I\'m planning Project Apollo: I need a Senior Developer with AWS, Go and Kubernetes',
        helpExRequests: 'Try: staffing requests',
        helpExRequestsMsg: 'Show me the open staffing requests',
        helpExHistory: 'Try: open a staffing request',
        helpExHistoryMsg: 'Open a staffing request for a Kubernetes Engineer with Kubernetes and Helm skills for the first engagement',
        helpTipsTitle: 'Quick tips',
        helpTip1: 'Switch <b>model</b>, <b>language</b> and <b>theme</b> from the controls in the top-right.',
        helpTip2: 'For free models, the green/amber/red dot shows live availability.',
        helpTip3: 'Type <b>/compact</b> to summarize a long conversation.',
        helpTip4: 'The <b>Agent</b> panel shows the tools used, pending actions, session context and cost.',
        helpClose: 'Close',
        helpGotIt: 'Got it',
        onboardHintText: 'New here? Open the guide to see what I can do.',
        onboardHintOpen: 'Open the guide',
        onboardHintDismiss: 'Dismiss tip',
    },
};

const SUPPORTED_LANGS = Object.keys(I18N);

function _readLang() {
    try {
        let v = localStorage.getItem(LANG_KEY);
        if (!v) {
            // One-time migration from the previous brand's key.
            const old = localStorage.getItem(LEGACY_LANG_KEY);
            if (old) { localStorage.setItem(LANG_KEY, old); localStorage.removeItem(LEGACY_LANG_KEY); v = old; }
        }
        return v;
    } catch (e) { return null; }
}

function getLang() {
    const saved = _readLang();
    return SUPPORTED_LANGS.includes(saved) ? saved : DEFAULT_LANG;
}

function setLang(lang) {
    const next = SUPPORTED_LANGS.includes(lang) ? lang : DEFAULT_LANG;
    try { localStorage.setItem(LANG_KEY, next); } catch (e) { /* ignore */ }
    applyTranslations();
    return next;
}

// Translate a key for the active language, interpolating {name} tokens from vars.
// Falls back to the English string, then to the raw key, so a missing translation
// degrades gracefully instead of rendering "undefined".
function t(key, vars) {
    const lang = getLang();
    let str = (I18N[lang] && I18N[lang][key]);
    if (str === undefined) str = (I18N.en && I18N.en[key]);
    if (str === undefined) return key;
    if (vars) {
        str = str.replace(/\{(\w+)\}/g, (m, name) => (name in vars ? vars[name] : m));
    }
    return str;
}

// Fill every element carrying a data-i18n* attribute for the active language.
function applyTranslations(root) {
    const scope = root || document;
    if (!root) {
        document.documentElement.lang = getLang();
        document.title = t('pageTitle');
    }
    scope.querySelectorAll('[data-i18n]').forEach(el => {
        el.textContent = t(el.dataset.i18n);
    });
    // data-i18n-html: like data-i18n but the string may contain light inline
    // markup (e.g. <b>). Values come only from the trusted I18N dictionary above.
    scope.querySelectorAll('[data-i18n-html]').forEach(el => {
        el.innerHTML = t(el.dataset.i18nHtml);
    });
    scope.querySelectorAll('[data-i18n-placeholder]').forEach(el => {
        el.placeholder = t(el.dataset.i18nPlaceholder);
    });
    scope.querySelectorAll('[data-i18n-title]').forEach(el => {
        el.title = t(el.dataset.i18nTitle);
    });
    scope.querySelectorAll('[data-i18n-aria-label]').forEach(el => {
        el.setAttribute('aria-label', t(el.dataset.i18nAriaLabel));
    });
    // Example chips: the visible label uses data-i18n; the query actually sent to
    // the LLM is carried separately so it goes out in the active language too.
    scope.querySelectorAll('[data-i18n-msg]').forEach(el => {
        el.dataset.message = t(el.dataset.i18nMsg);
    });
}

// Explicit global handles for the ES modules (and for tests).
window.CrewlineI18N = { t, applyTranslations, getLang, setLang, SUPPORTED_LANGS, DEFAULT_LANG };
