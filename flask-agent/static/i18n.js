// ── Lightweight client-side i18n ─────────────────────────────────────────────
// One dictionary per language, keyed by a stable string key. The active language
// is a per-browser choice persisted in localStorage (default Italian), mirroring
// how the model picker stores its selection. Adding a new language = add an entry
// to I18N below + an <option> to #lang-picker in index.html. Nothing else changes.
//
// applyTranslations() walks the DOM and fills any element carrying a data-i18n*
// attribute, so static markup stays declarative and switching language is a hot
// re-render (no reload). Dynamic strings built in app.js call t('key', {vars}).

const DEFAULT_LANG = 'it';
const LANG_KEY = 'skillmatch.language';

const I18N = {
    it: {
        pageTitle: 'SkillMatch - Assistente HR AI',
        brandTag: 'Assistente HR AI',
        modelLabel: '🧠 Modello',
        comboLoading: 'Caricamento…',
        comboSearchPlaceholder: '🔍 Cerca…',
        searchModelsAria: 'Cerca modelli',
        filterAll: 'Tutti',
        filterFree: 'Gratis',
        filterPaid: 'A pagamento',
        langLabel: '🌐 Lingua',
        clearBtn: '🔄 Nuova conversazione',
        clearBtnTitle: 'Reimposta conversazione',
        welcome: 'Ciao! Sono il tuo assistente HR AI. Posso aiutarti a trovare le persone giuste per i tuoi progetti, analizzare i gap di competenze e suggerire percorsi formativi. Come posso aiutarti oggi?',
        assistantLabel: 'Assistente:',
        exFindAzure: '🚀 Competenze Azure',
        exGapAnalysis: '📊 Analisi gap',
        exListTenders: '🏁 Elenca gare',
        exTrainingCourses: '📚 Corsi di formazione',
        exFindAzureMsg: 'Trova dipendenti con competenze Azure e Kubernetes',
        exGapAnalysisMsg: 'Analizza il gap di competenze per la gara TENDER-2025-001',
        exListTendersMsg: 'Mostra tutte le gare disponibili',
        exTrainingCoursesMsg: 'Suggerisci corsi per competenze di Cloud Computing',
        robotTitle: 'Assistente AI',
        robotSubtitle: 'Sempre pronto ad aiutarti!',
        robotAria: 'Robot assistente AI',
        inputPlaceholder: 'Scrivi qui la tua richiesta...',
        sendBtn: 'Invia',
        footer: 'SkillMatch — Demo Assistente HR AI',
        // Dynamic (built in app.js)
        modelDefault: '(predefinito)',
        noModelsMatch: 'Nessun modello corrisponde',
        comboSearchCount: '🔍 Cerca tra {count} modelli…',
        modelsCountTitle: '{count} modelli · provider: {provider}',
        liveCatalogSuffix: ' (catalogo live OpenRouter)',
        confirmReset: 'Reimpostare la conversazione e ricominciare?',
        resetting: '⏳ Reimpostazione...',
        resetSuccess: '✅ {message} ({count} messaggi cancellati)',
        resetError: '❌ Errore durante la reimpostazione della conversazione',
        resetConnError: '❌ Errore di connessione durante la reimpostazione',
        processing: '⏳ Elaborazione...',
        serverError: 'Errore del server ({status})',
        connError: '❌ Errore di connessione',
        noResponse: '(nessuna risposta)',
        mcpToolsUsed: 'Strumenti MCP usati: {tools}',
        // HITL confirmation card
        confirmTitle: '⚠️ Conferma azione',
        confirmYes: '✅ Conferma',
        confirmNo: '✖️ Annulla',
        confirmSimNote: 'ℹ️ Demo: l\'azione viene salvata nel servizio hr-api (dati di prova).',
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
        convEmpty: 'Nessuna conversazione',
        convUntitled: '(senza titolo)',
        convRename: 'Rinomina',
        convDelete: 'Elimina',
        convRenamePrompt: 'Nuovo titolo della conversazione:',
        convDeleteConfirm: 'Eliminare definitivamente questa conversazione?',
        convLoadError: '❌ Impossibile caricare la conversazione',
        // Help / onboarding guide
        helpBtnTitle: 'Guida e suggerimenti',
        helpTitle: 'Cosa posso fare per te',
        helpIntro: 'Sono il tuo assistente HR. Scrivi in linguaggio naturale, oppure usa uno di questi spunti per iniziare. Puoi riaprire questa guida quando vuoi dal pulsante “?”.',
        helpCardSearchTitle: '🔎 Ricerca dipendenti',
        helpCardSearchDesc: 'Trova le persone giuste filtrando per competenze.',
        helpCardGapTitle: '📊 Analisi gap di competenze',
        helpCardGapDesc: 'Confronta i requisiti di una gara con i profili disponibili.',
        helpCardTrainingTitle: '📚 Formazione',
        helpCardTrainingDesc: 'Suggerisco corsi per colmare le competenze mancanti.',
        helpCardProjectTitle: '🗂️ Pianificazione progetti',
        helpCardProjectDesc: 'Definisci i requisiti una volta e riusali nella conversazione.',
        helpCardJobsTitle: '💼 Posizioni aperte',
        helpCardJobsDesc: 'Esplora posizioni e candidature collegate alle gare.',
        helpCardHistoryTitle: '🕘 Cronologia e contesto',
        helpCardHistoryDesc: 'Le conversazioni restano salvate; “/compact” riassume quelle lunghe.',
        helpExSearch: 'Prova: competenze Azure',
        helpExSearchMsg: 'Trova dipendenti con competenze Azure e Kubernetes',
        helpExGap: 'Prova: analisi gap',
        helpExGapMsg: 'Analizza il gap di competenze per la gara TENDER-2025-001',
        helpExTraining: 'Prova: corsi cloud',
        helpExTrainingMsg: 'Suggerisci corsi per competenze di Cloud Computing',
        helpExProject: 'Prova: pianifica un progetto',
        helpExProjectMsg: 'Sto pianificando il Progetto Apollo: mi serve uno Sviluppatore Senior con AWS, Go e Kubernetes',
        helpExJobs: 'Prova: posizioni aperte',
        helpExJobsMsg: 'Mostra le posizioni aperte',
        helpExHistory: 'Prova: riassumi la chat',
        helpExHistoryMsg: '/compact',
        helpTipsTitle: '💡 Consigli rapidi',
        helpTip1: 'Cambia <b>modello</b> e <b>lingua</b> dai selettori in alto a destra.',
        helpTip2: 'Per i modelli gratuiti, il pallino 🟢/🟡/🔴 indica la disponibilità.',
        helpTip3: 'Scrivi <b>/compact</b> per riassumere una conversazione lunga.',
        helpTip4: 'Le conversazioni sono salvate: ritrovale nella barra laterale.',
        helpClose: 'Chiudi',
        helpGotIt: 'Ho capito',
        onboardHintText: '👋 Nuovo qui? Apri la guida per vedere cosa posso fare.',
        onboardHintOpen: 'Apri la guida',
        onboardHintDismiss: 'Chiudi suggerimento',
    },
    en: {
        pageTitle: 'SkillMatch - AI HR Assistant',
        brandTag: 'AI HR Assistant',
        modelLabel: '🧠 Model',
        comboLoading: 'Loading…',
        comboSearchPlaceholder: '🔍 Search…',
        searchModelsAria: 'Search models',
        filterAll: 'All',
        filterFree: 'Free',
        filterPaid: 'Paid',
        langLabel: '🌐 Language',
        clearBtn: '🔄 New Conversation',
        clearBtnTitle: 'Reset conversation',
        welcome: "Hi! I'm your AI HR assistant. I can help you find the right people for your projects, analyze skill gaps, and suggest training paths. How can I help you today?",
        assistantLabel: 'Assistant:',
        exFindAzure: '🚀 Find Azure skills',
        exGapAnalysis: '📊 Gap Analysis',
        exListTenders: '🏁 List Tenders',
        exTrainingCourses: '📚 Training Courses',
        exFindAzureMsg: 'Find employees with Azure and Kubernetes skills',
        exGapAnalysisMsg: 'Analyze the skill gap for tender TENDER-2025-001',
        exListTendersMsg: 'Show me all available tenders',
        exTrainingCoursesMsg: 'Suggest courses for Cloud Computing skills',
        robotTitle: 'AI Assistant',
        robotSubtitle: 'Always ready to help!',
        robotAria: 'AI assistant robot',
        inputPlaceholder: 'Type your request here...',
        sendBtn: 'Send',
        footer: 'SkillMatch — AI HR Assistant Demo',
        // Dynamic (built in app.js)
        modelDefault: '(default)',
        noModelsMatch: 'No models match',
        comboSearchCount: '🔍 Search {count} models…',
        modelsCountTitle: '{count} models · provider: {provider}',
        liveCatalogSuffix: ' (live OpenRouter catalog)',
        confirmReset: 'Reset the conversation and start over?',
        resetting: '⏳ Resetting...',
        resetSuccess: '✅ {message} ({count} messages cleared)',
        resetError: '❌ Error resetting the conversation',
        resetConnError: '❌ Connection error during reset',
        processing: '⏳ Processing...',
        serverError: 'Server error ({status})',
        connError: '❌ Connection error',
        noResponse: '(no response)',
        confirmTitle: '⚠️ Confirm action',
        confirmYes: '✅ Confirm',
        confirmNo: '✖️ Cancel',
        confirmSimNote: 'ℹ️ Demo: the action is saved to the hr-api service (sample data).',
        mcpToolsUsed: 'MCP Tools used: {tools}',
        // Model availability semaphore (tooltips)
        healthOk: 'Available',
        healthDegraded: 'Slow / unstable',
        healthDown: 'Unavailable / overloaded',
        healthUnknown: 'Checking availability…',
        healthPaid: 'Paid — generally reliable',
        healthUptime: 'uptime {uptime}%',
        // Conversation history sidebar
        convSidebarTitle: 'Conversations',
        newConvTitle: 'New conversation',
        convEmpty: 'No conversations yet',
        convUntitled: '(untitled)',
        convRename: 'Rename',
        convDelete: 'Delete',
        convRenamePrompt: 'New conversation title:',
        convDeleteConfirm: 'Permanently delete this conversation?',
        convLoadError: '❌ Could not load the conversation',
        // Help / onboarding guide
        helpBtnTitle: 'Guide & tips',
        helpTitle: 'What I can do for you',
        helpIntro: 'I\'m your HR assistant. Type in natural language, or use one of these starters. You can reopen this guide any time from the “?” button.',
        helpCardSearchTitle: '🔎 Employee search',
        helpCardSearchDesc: 'Find the right people by filtering on skills.',
        helpCardGapTitle: '📊 Skill-gap analysis',
        helpCardGapDesc: 'Compare a tender\'s requirements against available profiles.',
        helpCardTrainingTitle: '📚 Training',
        helpCardTrainingDesc: 'I suggest courses to close missing skills.',
        helpCardProjectTitle: '🗂️ Project planning',
        helpCardProjectDesc: 'Define requirements once and reuse them across the chat.',
        helpCardJobsTitle: '💼 Open positions',
        helpCardJobsDesc: 'Explore positions and applications tied to tenders.',
        helpCardHistoryTitle: '🕘 History & context',
        helpCardHistoryDesc: 'Conversations are saved; “/compact” summarizes long ones.',
        helpExSearch: 'Try: Azure skills',
        helpExSearchMsg: 'Find employees with Azure and Kubernetes skills',
        helpExGap: 'Try: gap analysis',
        helpExGapMsg: 'Analyze the skill gap for tender TENDER-2025-001',
        helpExTraining: 'Try: cloud courses',
        helpExTrainingMsg: 'Suggest courses for Cloud Computing skills',
        helpExProject: 'Try: plan a project',
        helpExProjectMsg: 'I\'m planning Project Apollo: I need a Senior Developer with AWS, Go and Kubernetes',
        helpExJobs: 'Try: open positions',
        helpExJobsMsg: 'Show me the open job positions',
        helpExHistory: 'Try: summarize the chat',
        helpExHistoryMsg: '/compact',
        helpTipsTitle: '💡 Quick tips',
        helpTip1: 'Switch <b>model</b> and <b>language</b> from the selectors in the top-right.',
        helpTip2: 'For free models, the 🟢/🟡/🔴 dot shows live availability.',
        helpTip3: 'Type <b>/compact</b> to summarize a long conversation.',
        helpTip4: 'Conversations are saved: find them again in the sidebar.',
        helpClose: 'Close',
        helpGotIt: 'Got it',
        onboardHintText: '👋 New here? Open the guide to see what I can do.',
        onboardHintOpen: 'Open the guide',
        onboardHintDismiss: 'Dismiss tip',
    },
};

const SUPPORTED_LANGS = Object.keys(I18N);

function getLang() {
    const saved = localStorage.getItem(LANG_KEY);
    return SUPPORTED_LANGS.includes(saved) ? saved : DEFAULT_LANG;
}

function setLang(lang) {
    const next = SUPPORTED_LANGS.includes(lang) ? lang : DEFAULT_LANG;
    localStorage.setItem(LANG_KEY, next);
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
function applyTranslations() {
    document.documentElement.lang = getLang();
    document.title = t('pageTitle');
    document.querySelectorAll('[data-i18n]').forEach(el => {
        el.textContent = t(el.dataset.i18n);
    });
    // data-i18n-html: like data-i18n but the string may contain light inline
    // markup (e.g. <b>). Values come only from the trusted I18N dictionary above.
    document.querySelectorAll('[data-i18n-html]').forEach(el => {
        el.innerHTML = t(el.dataset.i18nHtml);
    });
    document.querySelectorAll('[data-i18n-placeholder]').forEach(el => {
        el.placeholder = t(el.dataset.i18nPlaceholder);
    });
    document.querySelectorAll('[data-i18n-title]').forEach(el => {
        el.title = t(el.dataset.i18nTitle);
    });
    document.querySelectorAll('[data-i18n-aria-label]').forEach(el => {
        el.setAttribute('aria-label', t(el.dataset.i18nAriaLabel));
    });
    // Example chips: the visible label uses data-i18n; the query actually sent to
    // the LLM is carried separately so it goes out in the active language too.
    document.querySelectorAll('[data-i18n-msg]').forEach(el => {
        el.dataset.message = t(el.dataset.i18nMsg);
    });
}
