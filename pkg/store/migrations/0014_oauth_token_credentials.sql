-- A model credential can hold a Claude subscription token ("claude setup-token").
ALTER TABLE model_credentials DROP CONSTRAINT model_credentials_auth_scheme_check;
ALTER TABLE model_credentials ADD CONSTRAINT model_credentials_auth_scheme_check
    CHECK (auth_scheme IN ('api_key', 'bearer', 'oauth_token'));
