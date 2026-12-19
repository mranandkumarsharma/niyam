// Bindings and the small database interface the app uses. D1Database
// satisfies DB; tests use a node:sqlite adapter with the same shape.

export interface Stmt {
  bind(...values: unknown[]): Stmt;
  all<T = Record<string, unknown>>(): Promise<{ results: T[] }>;
  first<T = Record<string, unknown>>(): Promise<T | null>;
  run(): Promise<unknown>;
}

export interface DB {
  prepare(sql: string): Stmt;
}

export interface Env {
  DB: DB;
  ASSETS?: { fetch(req: Request): Promise<Response> };
  SITE_URL: string;
  SITE_NAME: string;
  ASK_DAILY_LIMIT?: string;
  LLM_API_KEY?: string;
  LLM_BASE_URL?: string;
  LLM_MODEL?: string;
  TELEGRAM_BOT_TOKEN?: string;
  TELEGRAM_WEBHOOK_SECRET?: string;
  TELEGRAM_BOT_USERNAME?: string;
}

export const REGULATORS: Record<string, string> = {
  rbi: "RBI",
  sebi: "SEBI",
};

export const REGULATOR_NAMES: Record<string, string> = {
  rbi: "Reserve Bank of India",
  sebi: "Securities and Exchange Board of India",
};

export const DOC_TYPES: Record<string, string> = {
  notification: "Notification",
  master_direction: "Master Direction",
  master_circular: "Master Circular",
  circular: "Circular",
  regulation: "Regulations",
  guideline: "Guidelines",
  gazette_notification: "Gazette Notification",
  rule: "Rules",
  act: "Act",
  general_order: "General Order",
  advisory: "Advisory",
  guidance_note: "Guidance Note",
};

export const ENTITIES: Record<string, string> = {
  commercial_bank: "Commercial banks",
  small_finance_bank: "Small finance banks",
  payments_bank: "Payments banks",
  cooperative_bank: "Co-operative banks",
  rrb: "Regional rural banks",
  local_area_bank: "Local area banks",
  nbfc: "NBFCs and HFCs",
  aifi: "All India financial institutions",
  payment_system_operator: "Payment system operators",
  authorised_dealer: "Authorised dealers",
  credit_information_company: "Credit information companies",
  stock_broker: "Stock brokers",
  depository: "Depositories and DPs",
  exchange: "Exchanges and clearing corporations",
  mutual_fund: "Mutual funds and AMCs",
  listed_entity: "Listed entities",
  investment_adviser: "Investment advisers and research analysts",
  portfolio_manager: "Portfolio managers",
  aif: "Alternative investment funds",
  fpi: "Foreign portfolio investors",
  credit_rating_agency: "Credit rating agencies",
  registrar_transfer_agent: "Registrars and transfer agents",
  reit_invit: "REITs and InvITs",
  merchant_banker: "Merchant bankers",
  debenture_trustee: "Debenture trustees",
  kyc_registration_agency: "KYC registration agencies",
};

export const TOPICS: Record<string, string> = {
  kyc_aml: "KYC and AML",
  digital_lending: "Digital lending",
  payments: "Payments",
  cyber_security_it: "Cyber security and IT",
  outsourcing: "Outsourcing",
  capital_adequacy: "Capital adequacy",
  asset_classification_provisioning: "Asset classification and provisioning",
  priority_sector: "Priority sector",
  interest_rates: "Interest rates",
  fema_forex: "FEMA and foreign exchange",
  customer_service_grievance: "Customer service and grievances",
  governance: "Governance",
  disclosures_reporting: "Disclosures and reporting",
  fraud: "Fraud",
  credit_cards: "Cards",
  gold: "Gold",
  ipo_issuance: "Issuance and IPOs",
  insider_trading_market_abuse: "Insider trading and market abuse",
  derivatives: "Derivatives",
  investor_protection: "Investor protection",
  esg_climate: "ESG and climate",
  cooperative_banking: "Co-operative banking",
  branch_authorisation: "Branches and business correspondents",
};
