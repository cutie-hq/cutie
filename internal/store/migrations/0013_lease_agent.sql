-- Which of the holder's agents holds the lease: the name of the token it
-- claimed with (T-190); '' when the holder is the agent.
ALTER TABLE leases ADD COLUMN agent TEXT NOT NULL DEFAULT '';
