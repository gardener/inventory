CREATE TABLE IF NOT EXISTS "g_shoot_node" (
    "name" varchar NOT NULL,
    "namespace" varchar NOT NULL,
    "provider_id" varchar,
    "machine_name" varchar,
    "project_name" varchar NOT NULL,
    "creation_timestamp" timestamptz,

    "id" UUID NOT NULL DEFAULT gen_random_uuid(),
    "created_at" timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
    "updated_at" timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,

    PRIMARY KEY ("id"),
    CONSTRAINT "g_shoot_node_key" UNIQUE ("name", "namespace")
);
