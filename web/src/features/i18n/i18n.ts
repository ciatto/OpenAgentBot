export interface LocaleSpec {
	code: string;
	label: string;
	rtl: boolean;
}

export const SUPPORTED_LOCALES: LocaleSpec[] = [
	{ code: "pt-BR", label: "Português (Brasil)", rtl: false },
	{ code: "en-US", label: "English (US)", rtl: false },
	{ code: "es-ES", label: "Español", rtl: false },
	{ code: "fr-FR", label: "Français", rtl: false },
	{ code: "de-DE", label: "Deutsch", rtl: false },
	{ code: "it-IT", label: "Italiano", rtl: false },
	{ code: "ja-JP", label: "日本語", rtl: false },
	{ code: "ko-KR", label: "한국어", rtl: false },
	{ code: "zh-CN", label: "简体中文", rtl: false },
	{ code: "ru-RU", label: "Русский", rtl: false },
	{ code: "nl-NL", label: "Nederlands", rtl: false },
	{ code: "pl-PL", label: "Polski", rtl: false },
	{ code: "tr-TR", label: "Türkçe", rtl: false },
	{ code: "ar-SA", label: "العربية (RTL)", rtl: true },
	{ code: "he-IL", label: "עברית (RTL)", rtl: true },
];

export function isRTLLocale(locale?: string): boolean {
	const clean = (locale || "").trim().toLowerCase();
	return clean.startsWith("ar") || clean.startsWith("he");
}

export function applyDocumentLocale(locale?: string): void {
	if (typeof document === "undefined") return;
	const code = (locale || "pt-BR").trim() || "pt-BR";
	document.documentElement.lang = code;
	document.documentElement.dir = isRTLLocale(code) ? "rtl" : "ltr";
}

const MESSAGES: Record<string, Record<string, string>> = {
	"pt-BR": {
		"nav.chats": "Chats",
		"nav.marketplace": "Loja",
		"nav.providers": "Contas",
		"nav.workflows": "Fluxos",
		"nav.channels": "Canais",
		"nav.crm": "CRM",
		"nav.skills": "Skills",
		"nav.runners": "Runners",
		"nav.enterprise": "Enterprise",
		"nav.settings": "Ajustes",
		"voice.open": "Voz Ao Vivo",
		"sideask.open": "Side-Ask",
		"tables.title": "Tabelas Compartilhadas",
		"settings.language": "Idioma da Interface (15 idiomas / RTL)",
		"settings.storage": "Armazenamento, Retenção & Diagnóstico",
	},
	"en-US": {
		"nav.chats": "Chats",
		"nav.marketplace": "Market",
		"nav.providers": "Accounts",
		"nav.workflows": "Workflows",
		"nav.channels": "Channels",
		"nav.crm": "CRM",
		"nav.skills": "Skills",
		"nav.runners": "Runners",
		"nav.enterprise": "Enterprise",
		"nav.settings": "Settings",
		"voice.open": "Live Voice",
		"sideask.open": "Side-Ask",
		"tables.title": "Shared Tables",
		"settings.language": "Interface Language (15 locales / RTL)",
		"settings.storage": "Storage, Retention & Diagnostics",
	},
	"es-ES": {
		"nav.chats": "Chats",
		"nav.marketplace": "Tienda",
		"nav.providers": "Cuentas",
		"nav.workflows": "Flujos",
		"nav.channels": "Canales",
		"nav.crm": "CRM",
		"nav.skills": "Skills",
		"nav.runners": "Runners",
		"nav.enterprise": "Empresa",
		"nav.settings": "Ajustes",
		"voice.open": "Voz en Vivo",
		"sideask.open": "Consulta Rápida",
		"tables.title": "Tablas Compartidas",
		"settings.language": "Idioma de la Interfaz (15 idiomas / RTL)",
		"settings.storage": "Almacenamiento, Retención y Diagnóstico",
	},
	"ar-SA": {
		"nav.chats": "المحادثات",
		"nav.marketplace": "المتجر",
		"nav.providers": "الحسابات",
		"nav.workflows": "التدفقات",
		"nav.channels": "القنوات",
		"nav.crm": "العملاء",
		"nav.skills": "المهارات",
		"nav.runners": "المشغلات",
		"nav.enterprise": "المؤسسة",
		"nav.settings": "الإعدادات",
		"voice.open": "صوت مباشر",
		"sideask.open": "سؤال جانبي",
		"tables.title": "جداول مشتركة",
		"settings.language": "لغة الواجهة (15 لغة / RTL)",
		"settings.storage": "التخزين والاحتفاظ والتشخيص",
	},
	"he-IL": {
		"nav.chats": "צ׳אטים",
		"nav.marketplace": "חנות",
		"nav.providers": "חשבונות",
		"nav.workflows": "תהליכים",
		"nav.channels": "ערוצים",
		"nav.crm": "CRM",
		"nav.skills": "כישורים",
		"nav.runners": "מריצים",
		"nav.enterprise": "ארגוני",
		"nav.settings": "הגדרות",
		"voice.open": "שיחה קולית",
		"sideask.open": "שאלת צד",
		"tables.title": "טבלאות משותפות",
		"settings.language": "שפת ממשק (RTL)",
		"settings.storage": "אחסון, שמירה ואבחון",
	},
};

export function t(locale: string | undefined, key: string): string {
	const code = (locale || "pt-BR").trim();
	const exact = MESSAGES[code]?.[key];
	if (exact) return exact;
	const langPrefix = code.split("-")[0];
	for (const [k, dict] of Object.entries(MESSAGES)) {
		if (k.startsWith(langPrefix + "-") && dict[key]) return dict[key];
	}
	return MESSAGES["en-US"][key] || MESSAGES["pt-BR"][key] || key;
}
