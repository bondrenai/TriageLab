export interface Repository {
  id: string;
  repository: string;
  default_role?: string;
  default_enabled?: boolean;
  include?: string[] | null;
  exclude?: string[] | null;
  token_env?: string;
  secret_name?: string;
  has_token?: boolean;
}

export interface RepositoryInput {
  repository: string;
  default_role: string;
  default_enabled: boolean;
  include: string[];
  exclude: string[];
  token?: string;
  token_env?: string;
  secret_name?: string;
  clear_token?: boolean;
}

export interface RepositorySelection {
  id: string;
  ref: string;
  role: string;
}
