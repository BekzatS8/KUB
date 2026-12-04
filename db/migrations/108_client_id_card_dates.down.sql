ALTER TABLE client_individual_profiles
    DROP COLUMN IF EXISTS id_issue_date,
    DROP COLUMN IF EXISTS id_expire_date;
