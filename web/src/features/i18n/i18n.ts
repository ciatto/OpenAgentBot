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
		"plugavel.unverified": "Não foi possível verificar a conexão agora. Atualize o status ou desconecte.",
		"plugavel.title": "Plugável",
		"plugavel.intro": "Conecte a sua conta do Plugável para usar sua IA e as ferramentas MCP de leitura no mesmo acesso.",
		"plugavel.loading": "Verificando conexão…",
		"plugavel.unavailable": "A conexão unificada não está disponível nesta instalação.",
		"plugavel.connect": "Conectar Plugável",
		"plugavel.starting": "Preparando autorização…",
		"plugavel.connected": "Sua IA e o MCP de leitura estão conectados.",
		"plugavel.disconnect": "Desconectar",
		"plugavel.disconnecting": "Desconectando…",
		"plugavel.reconnect": "Reconectar Plugável",
		"plugavel.expired": "A autorização expirou. Reconecte para retomar o uso.",
		"plugavel.error": "Não foi possível confirmar a conexão. Tente novamente.",
		"plugavel.owner_only": "Somente o proprietário deste workspace pode conectar ou desconectar.",
		"plugavel.revocation_unconfirmed": "Tentativa encerrada aqui; ainda não foi possível confirmar a revogação no Plugável.",
		"plugavel.refresh": "Atualizar status",
		"plugavel.hint": "Não compartilhe chaves ou tokens.",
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
		"plugavel.unverified": "Could not verify the connection right now. Refresh status or disconnect.",
		"plugavel.title": "Plugável",
		"plugavel.intro": "Connect your Plugável account to use your AI and read-only MCP tools through a single connection.",
		"plugavel.loading": "Checking connection…",
		"plugavel.unavailable": "Unified access is not available on this installation.",
		"plugavel.connect": "Connect Plugável",
		"plugavel.starting": "Preparing authorization…",
		"plugavel.connected": "Your AI and read-only MCP are connected.",
		"plugavel.disconnect": "Disconnect",
		"plugavel.disconnecting": "Disconnecting…",
		"plugavel.reconnect": "Reconnect Plugável",
		"plugavel.expired": "Authorization expired. Reconnect to continue.",
		"plugavel.error": "Could not verify the connection. Try again.",
		"plugavel.owner_only": "Only a workspace owner can connect or disconnect Plugável.",
		"plugavel.revocation_unconfirmed": "Disconnected here; revocation at Plugável could not be verified.",
		"plugavel.refresh": "Refresh status",
		"plugavel.hint": "Do not share keys or tokens.",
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
		"plugavel.unverified": "No se pudo verificar la conexión ahora. Actualiza el estado o desconecta.",
		"plugavel.title": "Plugável",
		"plugavel.intro": "Conecta tu cuenta de Plugável para usar tu IA y las herramientas MCP de solo lectura con una sola conexión.",
		"plugavel.loading": "Comprobando la conexión…",
		"plugavel.unavailable": "El acceso unificado no está disponible en esta instalación.",
		"plugavel.connect": "Conectar Plugável",
		"plugavel.starting": "Preparando la autorización…",
		"plugavel.connected": "Tu IA y el MCP de solo lectura están conectados.",
		"plugavel.disconnect": "Desconectar",
		"plugavel.disconnecting": "Desconectando…",
		"plugavel.reconnect": "Volver a conectar Plugável",
		"plugavel.expired": "La autorización ha caducado. Vuelve a conectar para continuar.",
		"plugavel.error": "No se pudo confirmar la conexión. Inténtalo de nuevo.",
		"plugavel.owner_only": "Solo un propietario de este espacio puede conectar o desconectar Plugável.",
		"plugavel.revocation_unconfirmed": "Desconectado aquí; no se pudo confirmar la revocación en Plugável.",
		"plugavel.refresh": "Actualizar estado",
		"plugavel.hint": "No compartas claves ni tokens.",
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
