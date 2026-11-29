-- A runner can name the model credential its reviews run on. It applies
-- instead of the organization's default, and a rule's credential beats both.
ALTER TABLE runners ADD COLUMN model_credential_id uuid REFERENCES model_credentials(id) ON DELETE SET NULL;

-- Where a run's credential came from: rule | default | runner, or empty for
-- none. Only a rule's is kept whichever runner takes the run. Runs queued
-- before this column existed keep the credential they were queued with.
ALTER TABLE runs ADD COLUMN model_credential_source text NOT NULL DEFAULT '';
UPDATE runs SET model_credential_source = 'rule' WHERE model_credential_id IS NOT NULL OR model_credential_name <> '';
