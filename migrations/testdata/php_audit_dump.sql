--
-- PostgreSQL database dump
--


-- Dumped from database version 18.4 (Homebrew)
-- Dumped by pg_dump version 18.4 (Homebrew)

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.migrations (
    id integer NOT NULL,
    migration character varying(255) NOT NULL,
    batch integer NOT NULL
);


--
-- Name: migrations_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.migrations_id_seq
    AS integer
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: migrations_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.migrations_id_seq OWNED BY public.migrations.id;


--
-- Name: sp_attachment_folders; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_attachment_folders (
    id bigint CONSTRAINT sp_document_folders_id_not_null NOT NULL,
    name character varying(255) CONSTRAINT sp_document_folders_name_not_null NOT NULL,
    parent_id bigint,
    scope character varying(255) DEFAULT 'internal'::character varying CONSTRAINT sp_document_folders_scope_not_null NOT NULL,
    visibility character varying(255) DEFAULT 'private'::character varying CONSTRAINT sp_document_folders_visibility_not_null NOT NULL,
    owner_type character varying(255),
    owner_id character varying(255),
    metadata json,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_attachment_links; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_attachment_links (
    id bigint NOT NULL,
    attachment_id bigint NOT NULL,
    record_id character varying(255) NOT NULL,
    record_type character varying(255) NOT NULL,
    collection_name character varying(255),
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_attachment_links_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_attachment_links_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_attachment_links_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_attachment_links_id_seq OWNED BY public.sp_attachment_links.id;


--
-- Name: sp_attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_attachments (
    id bigint NOT NULL,
    folder_id bigint,
    title character varying(255),
    caption text,
    disk character varying(255) NOT NULL,
    path character varying(255) NOT NULL,
    filename character varying(255) NOT NULL,
    mime_type character varying(255) NOT NULL,
    size bigint NOT NULL,
    visibility character varying(255) DEFAULT 'private'::character varying NOT NULL,
    temp_timeout timestamp(0) without time zone,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone,
    CONSTRAINT sp_attachments_visibility_check CHECK (((visibility)::text = ANY ((ARRAY['private'::character varying, 'public'::character varying, 'temp_private'::character varying, 'temp_public'::character varying])::text[])))
);


--
-- Name: sp_attachments_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_attachments_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_attachments_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_attachments_id_seq OWNED BY public.sp_attachments.id;


--
-- Name: sp_audit_logs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_audit_logs (
    id bigint NOT NULL,
    entity_name character varying(255),
    entity_type character varying(255),
    entity_id character varying(191),
    user_id character varying(191),
    event character varying(255),
    title character varying(255),
    subject character varying(255),
    recap text,
    old_data json,
    new_data json,
    metadata json,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone,
    ip_address character varying(255),
    user_agent character varying(255),
    request_id character varying(255)
);


--
-- Name: sp_audit_logs_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_audit_logs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_audit_logs_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_audit_logs_id_seq OWNED BY public.sp_audit_logs.id;


--
-- Name: sp_document_folders_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_document_folders_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_document_folders_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_document_folders_id_seq OWNED BY public.sp_attachment_folders.id;


--
-- Name: sp_model_has_roles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_model_has_roles (
    id bigint NOT NULL,
    model_type character varying(191) NOT NULL,
    model_id character varying(191) NOT NULL,
    role_id bigint NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_model_has_roles_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_model_has_roles_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_model_has_roles_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_model_has_roles_id_seq OWNED BY public.sp_model_has_roles.id;


--
-- Name: sp_model_permissions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_model_permissions (
    id bigint NOT NULL,
    model_type character varying(191) NOT NULL,
    model_id character varying(191) NOT NULL,
    permission_id bigint NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_model_permissions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_model_permissions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_model_permissions_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_model_permissions_id_seq OWNED BY public.sp_model_permissions.id;


--
-- Name: sp_permissions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_permissions (
    id bigint NOT NULL,
    name character varying(191) NOT NULL,
    "group" character varying(255),
    guard_name character varying(255) NOT NULL,
    description text,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_permissions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_permissions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_permissions_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_permissions_id_seq OWNED BY public.sp_permissions.id;


--
-- Name: sp_role_permissions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_role_permissions (
    id bigint NOT NULL,
    role_id bigint NOT NULL,
    permission_id bigint NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_role_permissions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_role_permissions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_role_permissions_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_role_permissions_id_seq OWNED BY public.sp_role_permissions.id;


--
-- Name: sp_roles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_roles (
    id bigint NOT NULL,
    name character varying(255) NOT NULL,
    key character varying(191),
    guard_name character varying(255) NOT NULL,
    description text,
    is_system boolean DEFAULT false,
    is_master boolean DEFAULT false,
    is_default boolean DEFAULT false,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_roles_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_roles_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_roles_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_roles_id_seq OWNED BY public.sp_roles.id;


--
-- Name: sp_webhook_deliveries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_webhook_deliveries (
    id bigint NOT NULL,
    endpoint_id bigint NOT NULL,
    event character varying(255) NOT NULL,
    payload json NOT NULL,
    response_status integer,
    response_body text,
    status character varying(255) DEFAULT 'pending'::character varying NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_webhook_deliveries_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_webhook_deliveries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_webhook_deliveries_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_webhook_deliveries_id_seq OWNED BY public.sp_webhook_deliveries.id;


--
-- Name: sp_webhook_endpoints; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_webhook_endpoints (
    id bigint NOT NULL,
    name character varying(255) NOT NULL,
    url character varying(255) NOT NULL,
    secret character varying(255) NOT NULL,
    is_active boolean DEFAULT true NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_webhook_endpoints_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_webhook_endpoints_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_webhook_endpoints_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_webhook_endpoints_id_seq OWNED BY public.sp_webhook_endpoints.id;


--
-- Name: sp_webhook_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sp_webhook_subscriptions (
    id bigint NOT NULL,
    endpoint_id bigint NOT NULL,
    table_name character varying(255) NOT NULL,
    event character varying(255) NOT NULL,
    created_at timestamp(0) without time zone,
    updated_at timestamp(0) without time zone
);


--
-- Name: sp_webhook_subscriptions_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.sp_webhook_subscriptions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: sp_webhook_subscriptions_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.sp_webhook_subscriptions_id_seq OWNED BY public.sp_webhook_subscriptions.id;


--
-- Name: migrations id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.migrations ALTER COLUMN id SET DEFAULT nextval('public.migrations_id_seq'::regclass);


--
-- Name: sp_attachment_folders id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachment_folders ALTER COLUMN id SET DEFAULT nextval('public.sp_document_folders_id_seq'::regclass);


--
-- Name: sp_attachment_links id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachment_links ALTER COLUMN id SET DEFAULT nextval('public.sp_attachment_links_id_seq'::regclass);


--
-- Name: sp_attachments id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachments ALTER COLUMN id SET DEFAULT nextval('public.sp_attachments_id_seq'::regclass);


--
-- Name: sp_audit_logs id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_audit_logs ALTER COLUMN id SET DEFAULT nextval('public.sp_audit_logs_id_seq'::regclass);


--
-- Name: sp_model_has_roles id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_has_roles ALTER COLUMN id SET DEFAULT nextval('public.sp_model_has_roles_id_seq'::regclass);


--
-- Name: sp_model_permissions id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_permissions ALTER COLUMN id SET DEFAULT nextval('public.sp_model_permissions_id_seq'::regclass);


--
-- Name: sp_permissions id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_permissions ALTER COLUMN id SET DEFAULT nextval('public.sp_permissions_id_seq'::regclass);


--
-- Name: sp_role_permissions id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_role_permissions ALTER COLUMN id SET DEFAULT nextval('public.sp_role_permissions_id_seq'::regclass);


--
-- Name: sp_roles id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_roles ALTER COLUMN id SET DEFAULT nextval('public.sp_roles_id_seq'::regclass);


--
-- Name: sp_webhook_deliveries id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_deliveries ALTER COLUMN id SET DEFAULT nextval('public.sp_webhook_deliveries_id_seq'::regclass);


--
-- Name: sp_webhook_endpoints id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_endpoints ALTER COLUMN id SET DEFAULT nextval('public.sp_webhook_endpoints_id_seq'::regclass);


--
-- Name: sp_webhook_subscriptions id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_subscriptions ALTER COLUMN id SET DEFAULT nextval('public.sp_webhook_subscriptions_id_seq'::regclass);


--
-- Data for Name: migrations; Type: TABLE DATA; Schema: public; Owner: -
--

INSERT INTO public.migrations (id, migration, batch) VALUES (1, '0001_01_01_000000_testbench_create_users_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (2, '0001_01_01_000001_testbench_create_cache_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (3, '0001_01_01_000002_testbench_create_jobs_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (4, '2024_01_01_000000_create_sp_attachments_tables', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (5, '2024_01_01_000001_create_sp_webhooks_tables', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (6, '2025_01_27_000000_create_audit_logs_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (7, '2025_02_27_000000_rename_and_enhance_sp_audit_logs_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (8, '2026_05_13_000000_create_sp_permissions_tables', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (9, '2026_08_02_000000_rename_sp_document_folders_table', 1);
INSERT INTO public.migrations (id, migration, batch) VALUES (10, '2026_08_05_000000_convert_client_reference_columns_to_string', 1);


--
-- Data for Name: sp_attachment_folders; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_attachment_links; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_attachments; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_audit_logs; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_model_has_roles; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_model_permissions; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_permissions; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_role_permissions; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_roles; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_webhook_deliveries; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_webhook_endpoints; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Data for Name: sp_webhook_subscriptions; Type: TABLE DATA; Schema: public; Owner: -
--



--
-- Name: migrations_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.migrations_id_seq', 10, true);


--
-- Name: sp_attachment_links_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_attachment_links_id_seq', 1, false);


--
-- Name: sp_attachments_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_attachments_id_seq', 1, false);


--
-- Name: sp_audit_logs_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_audit_logs_id_seq', 1, false);


--
-- Name: sp_document_folders_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_document_folders_id_seq', 1, false);


--
-- Name: sp_model_has_roles_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_model_has_roles_id_seq', 1, false);


--
-- Name: sp_model_permissions_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_model_permissions_id_seq', 1, false);


--
-- Name: sp_permissions_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_permissions_id_seq', 1, false);


--
-- Name: sp_role_permissions_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_role_permissions_id_seq', 1, false);


--
-- Name: sp_roles_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_roles_id_seq', 1, false);


--
-- Name: sp_webhook_deliveries_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_webhook_deliveries_id_seq', 1, false);


--
-- Name: sp_webhook_endpoints_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_webhook_endpoints_id_seq', 1, false);


--
-- Name: sp_webhook_subscriptions_id_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.sp_webhook_subscriptions_id_seq', 1, false);


--
-- Name: migrations migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.migrations
    ADD CONSTRAINT migrations_pkey PRIMARY KEY (id);


--
-- Name: sp_attachment_links sp_attachment_links_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachment_links
    ADD CONSTRAINT sp_attachment_links_pkey PRIMARY KEY (id);


--
-- Name: sp_attachments sp_attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachments
    ADD CONSTRAINT sp_attachments_pkey PRIMARY KEY (id);


--
-- Name: sp_audit_logs sp_audit_logs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_audit_logs
    ADD CONSTRAINT sp_audit_logs_pkey PRIMARY KEY (id);


--
-- Name: sp_attachment_folders sp_document_folders_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_attachment_folders
    ADD CONSTRAINT sp_document_folders_pkey PRIMARY KEY (id);


--
-- Name: sp_model_has_roles sp_model_has_roles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_has_roles
    ADD CONSTRAINT sp_model_has_roles_pkey PRIMARY KEY (id);


--
-- Name: sp_model_has_roles sp_model_has_roles_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_has_roles
    ADD CONSTRAINT sp_model_has_roles_unique UNIQUE (model_type, model_id, role_id);


--
-- Name: sp_model_permissions sp_model_permissions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_permissions
    ADD CONSTRAINT sp_model_permissions_pkey PRIMARY KEY (id);


--
-- Name: sp_model_permissions sp_model_permissions_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_permissions
    ADD CONSTRAINT sp_model_permissions_unique UNIQUE (model_type, model_id, permission_id);


--
-- Name: sp_permissions sp_permissions_name_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_permissions
    ADD CONSTRAINT sp_permissions_name_unique UNIQUE (name);


--
-- Name: sp_permissions sp_permissions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_permissions
    ADD CONSTRAINT sp_permissions_pkey PRIMARY KEY (id);


--
-- Name: sp_role_permissions sp_role_permissions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_role_permissions
    ADD CONSTRAINT sp_role_permissions_pkey PRIMARY KEY (id);


--
-- Name: sp_role_permissions sp_role_permissions_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_role_permissions
    ADD CONSTRAINT sp_role_permissions_unique UNIQUE (role_id, permission_id);


--
-- Name: sp_roles sp_roles_key_unique; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_roles
    ADD CONSTRAINT sp_roles_key_unique UNIQUE (key);


--
-- Name: sp_roles sp_roles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_roles
    ADD CONSTRAINT sp_roles_pkey PRIMARY KEY (id);


--
-- Name: sp_webhook_deliveries sp_webhook_deliveries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_deliveries
    ADD CONSTRAINT sp_webhook_deliveries_pkey PRIMARY KEY (id);


--
-- Name: sp_webhook_endpoints sp_webhook_endpoints_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_endpoints
    ADD CONSTRAINT sp_webhook_endpoints_pkey PRIMARY KEY (id);


--
-- Name: sp_webhook_subscriptions sp_webhook_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_webhook_subscriptions
    ADD CONSTRAINT sp_webhook_subscriptions_pkey PRIMARY KEY (id);


--
-- Name: sp_attachment_links_attachment_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachment_links_attachment_id_index ON public.sp_attachment_links USING btree (attachment_id);


--
-- Name: sp_attachment_links_collection_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachment_links_collection_name_index ON public.sp_attachment_links USING btree (collection_name);


--
-- Name: sp_attachment_links_record_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachment_links_record_id_index ON public.sp_attachment_links USING btree (record_id);


--
-- Name: sp_attachment_links_record_type_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachment_links_record_type_index ON public.sp_attachment_links USING btree (record_type);


--
-- Name: sp_attachment_links_record_type_record_id_collection_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachment_links_record_type_record_id_collection_name_index ON public.sp_attachment_links USING btree (record_type, record_id, collection_name);


--
-- Name: sp_attachments_folder_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachments_folder_id_index ON public.sp_attachments USING btree (folder_id);


--
-- Name: sp_attachments_temp_timeout_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_attachments_temp_timeout_index ON public.sp_attachments USING btree (temp_timeout);


--
-- Name: sp_audit_logs_created_at_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_audit_logs_created_at_index ON public.sp_audit_logs USING btree (created_at);


--
-- Name: sp_audit_logs_entity_type_entity_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_audit_logs_entity_type_entity_id_index ON public.sp_audit_logs USING btree (entity_type, entity_id);


--
-- Name: sp_audit_logs_event_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_audit_logs_event_index ON public.sp_audit_logs USING btree (event);


--
-- Name: sp_audit_logs_user_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_audit_logs_user_id_index ON public.sp_audit_logs USING btree (user_id);


--
-- Name: sp_document_folders_owner_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_document_folders_owner_id_index ON public.sp_attachment_folders USING btree (owner_id);


--
-- Name: sp_document_folders_owner_type_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_document_folders_owner_type_index ON public.sp_attachment_folders USING btree (owner_type);


--
-- Name: sp_document_folders_parent_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_document_folders_parent_id_index ON public.sp_attachment_folders USING btree (parent_id);


--
-- Name: sp_document_folders_scope_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_document_folders_scope_index ON public.sp_attachment_folders USING btree (scope);


--
-- Name: sp_document_folders_visibility_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_document_folders_visibility_index ON public.sp_attachment_folders USING btree (visibility);


--
-- Name: sp_model_has_roles_model_type_model_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_model_has_roles_model_type_model_id_index ON public.sp_model_has_roles USING btree (model_type, model_id);


--
-- Name: sp_model_has_roles_role_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_model_has_roles_role_id_index ON public.sp_model_has_roles USING btree (role_id);


--
-- Name: sp_model_permissions_model_type_model_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_model_permissions_model_type_model_id_index ON public.sp_model_permissions USING btree (model_type, model_id);


--
-- Name: sp_permissions_group_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_permissions_group_index ON public.sp_permissions USING btree ("group");


--
-- Name: sp_permissions_guard_name_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_permissions_guard_name_name_index ON public.sp_permissions USING btree (guard_name, name);


--
-- Name: sp_roles_guard_name_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_roles_guard_name_name_index ON public.sp_roles USING btree (guard_name, name);


--
-- Name: sp_roles_is_default_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_roles_is_default_index ON public.sp_roles USING btree (is_default);


--
-- Name: sp_roles_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_roles_name_index ON public.sp_roles USING btree (name);


--
-- Name: sp_webhook_deliveries_endpoint_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_deliveries_endpoint_id_index ON public.sp_webhook_deliveries USING btree (endpoint_id);


--
-- Name: sp_webhook_deliveries_event_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_deliveries_event_index ON public.sp_webhook_deliveries USING btree (event);


--
-- Name: sp_webhook_deliveries_status_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_deliveries_status_index ON public.sp_webhook_deliveries USING btree (status);


--
-- Name: sp_webhook_subscriptions_endpoint_id_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_subscriptions_endpoint_id_index ON public.sp_webhook_subscriptions USING btree (endpoint_id);


--
-- Name: sp_webhook_subscriptions_event_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_subscriptions_event_index ON public.sp_webhook_subscriptions USING btree (event);


--
-- Name: sp_webhook_subscriptions_table_name_index; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX sp_webhook_subscriptions_table_name_index ON public.sp_webhook_subscriptions USING btree (table_name);


--
-- Name: sp_model_has_roles sp_model_has_roles_role_id_foreign; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_has_roles
    ADD CONSTRAINT sp_model_has_roles_role_id_foreign FOREIGN KEY (role_id) REFERENCES public.sp_roles(id) ON DELETE CASCADE;


--
-- Name: sp_model_permissions sp_model_permissions_permission_id_foreign; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_model_permissions
    ADD CONSTRAINT sp_model_permissions_permission_id_foreign FOREIGN KEY (permission_id) REFERENCES public.sp_permissions(id) ON DELETE CASCADE;


--
-- Name: sp_role_permissions sp_role_permissions_permission_id_foreign; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_role_permissions
    ADD CONSTRAINT sp_role_permissions_permission_id_foreign FOREIGN KEY (permission_id) REFERENCES public.sp_permissions(id) ON DELETE CASCADE;


--
-- Name: sp_role_permissions sp_role_permissions_role_id_foreign; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sp_role_permissions
    ADD CONSTRAINT sp_role_permissions_role_id_foreign FOREIGN KEY (role_id) REFERENCES public.sp_roles(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--


